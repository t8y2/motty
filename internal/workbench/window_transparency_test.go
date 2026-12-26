package workbench

import (
	"context"
	"fmt"
	"math"
	"sort"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/i18n"
	layoutcore "motty/internal/workspace"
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
	if state.theme.Card.Alpha != state.pal.surface.Alpha || state.theme.Background.Alpha != state.pal.workspace.Alpha {
		t.Fatalf("interface component theme surfaces were not scaled: %+v", state.Theme())
	}
	if state.theme.Popover.Alpha != baseSurface.Alpha || state.theme.Popover != baseSurface {
		t.Fatalf("popover surface should keep its original unscaled color: got %+v want %+v", state.theme.Popover, baseSurface)
	}
	if state.theme.Foreground.Alpha != 1 || state.pal.text.Alpha != baseText.Alpha || state.Theme().Tooltip.Text.Alpha != 1 {
		t.Fatal("interface opacity must leave text colors opaque")
	}
	if _, ok := hitByIDSnapshot(driver.Snapshot().Hits, hitInterfaceBlur); !ok {
		t.Fatal("interface blur setting is missing from Appearance -> Window")
	}

	state.openCommandPalette()
	size := gfx.Size{Width: 900, Height: 700}
	var canvas gfx.Canvas
	for range 3 {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
	// Real ui.Dialog goes through our wrapped base.PaintDialog: one card fill at
	// alpha 0.40 and no scrim over the card interior.
	dialogFillFound := false
	for _, r := range canvas.Rectangles() {
		b := r.Bounds
		if r.Layer >= dialogLayer && b.Width > 0 && b.Width <= commandPaletteWidth &&
			abs32f(r.Color.Alpha-0.4) < 0.01 && r.Color.Red == state.theme.Popover.Red && r.Color.Green == state.theme.Popover.Green && r.Color.Blue == state.theme.Popover.Blue {
			dialogFillFound = true
			break
		}
	}
	if !dialogFillFound {
		t.Fatal("command palette dialog did not paint a single 0.40-alpha popover card fill")
	}
	state.closeModal()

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

	// Even on the very first paint and after a live resize, non-terminal shell
	// ground never covers a terminal body rectangle.
	state.terminalTransparency.Value = 60
	for _, sz := range []gfx.Size{{Width: 1200, Height: 800}, {Width: 1003, Height: 733}} {
		var frameCanvas gfx.Canvas
		state.Paint(&frameCanvas, sz)
		state.refreshWorkspaceViews()
		paneFrame := state.workspacePixelBounds(sz)
		checked := 0
		for i := range state.panes {
			pane := state.panes[i]
			if pane.Bounds.Width <= 0 || pane.Bounds.Height <= 0 {
				continue
			}
			session, ok := state.sessionByIDPointer(pane.SessionID)
			if !ok || !state.paintsTerminalPane(session) {
				continue
			}
			pr := pixelBounds(paneFrame, pane.Bounds)
			body := gfx.Rect{X: pr.X, Y: pr.Y, Width: pr.Width, Height: pr.Height}
			if state.paneInSplit(session.ID) || (!state.paneIsInactive(session.ID) && session.term.find.open) {
				body.Y += infoBarHeight
				body.Height -= infoBarHeight
			}
			cx, cy := body.X+body.Width/2, body.Y+body.Height/2
			for _, region := range state.shellGapRegions(&frameCanvas, sz) {
				if cx >= region.X && cx <= region.X+region.Width && cy >= region.Y && cy <= region.Y+region.Height {
					t.Fatalf("shell ground gap %+v covers terminal body center at size %+v", region, sz)
				}
			}
			checked++
		}
		if checked == 0 {
			t.Fatal("no terminal panes checked for shell ground overlap")
		}
	}
}

func TestFileTransferListsFollowInterfaceTransparency(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	state.options.TerminalTransparency = true
	state.options.DynamicWindowTransparency = true
	state.windowComposited.Store(true)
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

func TestInterfaceTransparencyCompositingGuardAndLockPage(t *testing.T) {
	baseAlpha := float32(1)
	t.Run("unsupported host never scales surfaces", func(t *testing.T) {
		options := testOptions(t)
		options.TerminalTransparency = false
		options.DynamicWindowTransparency = false
		state := newTestState(t, options)
		state.windowComposited.Store(true)
		state.chooseAppearanceMode(appearanceCustom)
		setInterfaceTransparencyForTest(state, 60)
		state.syncInterfaceTransparency()
		if got := state.pal.surface.Alpha; got != baseAlpha || state.effectiveInterfaceTransparency() != 0 {
			t.Fatalf("non-compositing host scaled surfaces: alpha=%v", got)
		}
		config := state.WindowConfig(app.Config{WindowMode: app.WindowCustomTitlebar})
		if config.Transparent || config.WindowTransparency != nil {
			t.Fatal("host without transparent-window support was given native transparency")
		}
	})

	t.Run("compositor loss and restore refresh palette", func(t *testing.T) {
		options := testOptions(t)
		options.TerminalTransparency = true
		options.DynamicWindowTransparency = true
		options.WindowBlur = true
		state := newTestState(t, options)
		state.chooseAppearanceMode(appearanceCustom)
		setInterfaceTransparencyForTest(state, 60)
		state.interfaceBlur.Value = 25
		config := state.WindowConfig(app.Config{WindowMode: app.WindowCustomTitlebar, ClearColor: app.Color{Alpha: 1}})
		config.OnTransparentChange(true)
		if got := state.pal.surface.Alpha; got < 0.39 || got > 0.41 {
			t.Fatalf("composited surface alpha = %v, want 0.40", got)
		}
		if got := config.WindowBlur().Radius; got != 25 {
			t.Fatalf("composited interface blur radius = %d, want 25", got)
		}
		config.OnTransparentChange(false)
		if state.windowComposited.Load() || state.pal.surface.Alpha != baseAlpha || state.theme.Popover.Alpha != baseAlpha || state.effectiveInterfaceTransparency() != 0 {
			t.Fatalf("OnTransparentChange(false) did not restore opaque palette: surface=%v popover=%v", state.pal.surface.Alpha, state.theme.Popover.Alpha)
		}
		if got := config.WindowBlur().Radius; got != 0 {
			t.Fatalf("interface blur remained active on uncomposited window: %d", got)
		}
		config.OnTransparentChange(true)
		if got := state.pal.surface.Alpha; got < 0.39 || got > 0.41 {
			t.Fatalf("OnTransparentChange(true) did not reapply scaled palette: alpha=%v", got)
		}

		// Full-page application lock screen stays opaque and turns off native transparency.
		state.appProtection.locked.Store(true)
		defer state.appProtection.locked.Store(false)
		state.syncInterfaceTransparency()
		if state.pal.workspace.Alpha != 1 || state.pal.shell.Alpha != 1 || config.WindowTransparency() {
			t.Fatalf("lock page did not force opaque palette/composition: workspace=%v shell=%v", state.pal.workspace.Alpha, state.pal.shell.Alpha)
		}
		var canvas gfx.Canvas
		size := gfx.Size{Width: 1200, Height: 800}
		state.Paint(&canvas, size)
		covered := false
		for _, r := range canvas.Rectangles() {
			b := r.Bounds
			if b.X <= 600 && b.X+b.Width >= 600 && b.Y <= 400 && b.Y+b.Height >= 400 && r.Color.Alpha < 1 {
				t.Fatalf("lock page has translucent backing over its surface: %+v alpha=%v", b, r.Color.Alpha)
			}
			if b.X <= 600 && b.X+b.Width >= 600 && b.Y <= 400 && b.Y+b.Height >= 400 && r.Color.Alpha == 1 {
				covered = true
			}
		}
		if !covered {
			t.Fatal("lock page did not paint an opaque ground")
		}
	})
}

func TestInterfaceBlurPrecedenceWithTerminalBlur(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.TerminalTransparency = true
	state.options.DynamicWindowTransparency = true
	state.options.WindowBlur = true
	state.windowComposited.Store(true)
	workspace := state.deck.ActiveWorkspace()
	state.chooseAppearanceMode(appearanceCustom)
	setInterfaceTransparencyForTest(state, 40)
	state.terminalTransparency.Value = 50
	state.terminalBlur.Value = 30
	state.interfaceBlur.Value = 70
	config := state.WindowConfig(app.Config{WindowMode: app.WindowCustomTitlebar})
	state.syncInterfaceTransparency()
	if state.desktopTransparency() <= 0 {
		t.Fatal("terminal ground should show desktop")
	}
	if got := config.WindowBlur().Radius; got != 30 {
		t.Fatalf("terminal blur should win on main terminal ground: radius=%d, want 30", got)
	}
	if got := state.windowBlurStyle(false).Radius; got != 70 {
		t.Fatalf("child windows should use interface blur: radius=%d, want 70", got)
	}
	state.terminalBlur.Value = 0
	if got := config.WindowBlur().Radius; got != 70 {
		t.Fatalf("interface blur should apply when terminal blur is off: radius=%d, want 70", got)
	}
	state.terminalBlur.Value = 30
	state.openSettingsCategory(settingsAppearance)
	state.syncInterfaceTransparency()
	if state.desktopTransparency() != 0 || config.WindowBlur().Radius != 70 {
		t.Fatalf("settings page must not use terminal blur: blur=%d", config.WindowBlur().Radius)
	}
	state.activateWorkspace(workspace)
}

func TestDockedFilesPanelOpaqueOverBackgroundPicture(t *testing.T) {
	state, _, _, _ := openTestSFTP(t)
	state.chooseAppearanceMode(appearanceCustom)
	state.bg.set, state.bg.disabled, state.bg.pix = true, false, make([]byte, 4*4*4)
	state.bg.width, state.bg.height, state.bg.id = 4, 4, 1
	if !state.showsBackground() {
		t.Fatal("expected background picture to be showing")
	}
	setInterfaceTransparencyForTest(state, 0)
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	for range 4 {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
	if !state.chrome.shellBackdrop {
		t.Fatal("picture should skip the shell root background")
	}
	var listRect gfx.Rect
	for _, hit := range canvas.Hits() {
		if hit.ID == hitSFTPListBackground {
			listRect = hit.Bounds
		}
	}
	if listRect.Width <= 0 {
		t.Fatal("side file list not painted")
	}
	x, y := listRect.X+listRect.Width*0.4, listRect.Y+listRect.Height*0.7
	covering := 0
	for _, r := range canvas.Rectangles() {
		b := r.Bounds
		if b.X <= x && b.X+b.Width >= x && b.Y <= y && b.Y+b.Height >= y && r.Color.Alpha > 0 {
			covering++
			if r.Color.Alpha != 1 {
				t.Fatalf("panel backing over picture is not fully opaque: %+v", r)
			}
		}
	}
	if covering != 1 {
		t.Fatalf("docked files panel over picture has %d backing fills, want exactly 1 opaque fill", covering)
	}
	if ground := state.sideFilePanelGround(); ground.Alpha != 1 {
		t.Fatalf("panel ground at 0%% interface transparency = %+v, want opaque", ground)
	}
}

func TestInterfaceTransparencyPaintsSingleChromeGround(t *testing.T) {
	options := testOptions(t)
	options.TerminalTransparency = true
	options.DynamicWindowTransparency = true
	state := newTestState(t, options)
	state.windowComposited.Store(true)
	state.chooseAppearanceMode(appearanceCustom)
	setInterfaceTransparencyForTest(state, 60)
	state.openSettingsCategory(settingsAppearance)
	size := gfx.Size{Width: 1400, Height: 1000}

	assertAlpha := func(canvas *gfx.Canvas, label string, x, y float32, wantCount bool) {
		t.Helper()
		alpha := float32(0)
		covering := 0
		for _, r := range canvas.Rectangles() {
			b := r.Bounds
			if r.Color.Alpha > 0 && x >= b.X && x <= b.X+b.Width && y >= b.Y && y <= b.Y+b.Height {
				covering++
				alpha = r.Color.Alpha + alpha*(1-r.Color.Alpha)
			}
		}
		if alpha < 0.39 || alpha > 0.41 {
			t.Fatalf("%s at (%.1f,%.1f): cumulative alpha %.3f, want 0.40", label, x, y, alpha)
		}
		if wantCount && covering != 1 {
			t.Fatalf("%s at (%.1f,%.1f): %d fills, want exactly 1", label, x, y, covering)
		}
	}

	var canvas gfx.Canvas
	paint := func() {
		t.Helper()
		canvas.Reset()
		state.Paint(&canvas, size)
		wsFormula, navFormula := state.nonFullPageShellRects(size)
		if wsFormula != state.chrome.workspaceSlot.Rect() {
			t.Fatalf("workspace slot formula %+v != laid out %+v", wsFormula, state.chrome.workspaceSlot.Rect())
		}
		if state.navigationRailShown() {
			if !state.chrome.navigationBox.Valid() || navFormula != state.chrome.navigationBox.Rect() {
				t.Fatalf("nav formula %+v != laid out %+v", navFormula, state.chrome.navigationBox.Rect())
			}
		}
	}

	paint()
	ws := state.chrome.workspaceSlot.Rect()
	assertAlpha(&canvas, "left margin", ws.X-3, ws.Y+200, true)
	assertAlpha(&canvas, "right outer margin", ws.X+ws.Width+3, ws.Y+200, true)
	assertAlpha(&canvas, "bottom outer margin", ws.X+200, ws.Y+ws.Height+3, true)
	assertAlpha(&canvas, "workspace ground", ws.X+200, ws.Y+200, true)

	// Hidden navigation: the left frame margin must get scaled pal.shell once.
	state.appNavigation.hide = true
	paint()
	ws = state.chrome.workspaceSlot.Rect()
	leftReserve := state.toolbarDockSideReserveFor(true, false)
	if ws.X-leftReserve < 4 {
		t.Fatalf("hidden-nav left margin too narrow for sample: ws.X=%v leftReserve=%v", ws.X, leftReserve)
	}
	assertAlpha(&canvas, "hidden-nav left margin", leftReserve+(ws.X-leftReserve)/2, ws.Y+200, true)

	// Assistant card beside the section: its card ground and 7px inter-card gap
	// must each be covered once without shell ground underneath the card.
	state.appNavigation.hide = false
	state.setAIPanelOpen(true)
	defer state.setAIPanelOpen(false)
	paint()
	section := state.aiSection(size)
	if !section.ok {
		t.Fatal("assistant section card not docked on settings page")
	}
	if section.gap.Width > 0 {
		assertAlpha(&canvas, "assistant gap", section.gap.X+section.gap.Width/2, section.gap.Y+120, true)
	}
	// The section assistant card draws its own pal.workspace ground (as mesh
	// geometry rather than Rectangle entries), so assert geometrically that no
	// shell ground fill overlaps any part of the card rectangle.
	gapRegions := state.shellGapRegions(&canvas, size)
	for _, region := range gapRegions {
		ox := min(region.X+region.Width, section.card.X+section.card.Width) - max(region.X, section.card.X)
		oy := min(region.Y+region.Height, section.card.Y+section.card.Height) - max(region.Y, section.card.Y)
		if ox > 0 && oy > 0 {
			t.Fatalf("shell ground region %+v overlaps section assistant card %+v by %.1fx%.1f", region, section.card, ox, oy)
		}
	}
}

func TestNonTerminalAndEmptyPanesDoNotStackShellGround(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok {
		t.Fatal("active session not found")
	}
	state.options.TerminalTransparency = true
	state.options.DynamicWindowTransparency = true
	state.windowComposited.Store(true)
	workspace := state.deck.ActiveWorkspace()
	state.chooseAppearanceMode(appearanceCustom)
	setInterfaceTransparencyForTest(state, 60)
	size := gfx.Size{Width: 1400, Height: 900}

	checkPanePoint := func(label string, x, y float32, frame gfx.Canvas) {
		t.Helper()
		for _, region := range state.shellGapRegions(&frame, size) {
			if x >= region.X && x <= region.X+region.Width && y >= region.Y && y <= region.Y+region.Height {
				t.Fatalf("%s point (%.1f,%.1f) is inside shell ground region %+v", label, x, y, region)
			}
		}
		alpha := float32(0)
		covering := 0
		for _, r := range frame.Rectangles() {
			b := r.Bounds
			if r.Color.Alpha > 0 && x >= b.X && x <= b.X+b.Width && y >= b.Y && y <= b.Y+b.Height {
				covering++
				alpha = r.Color.Alpha + alpha*(1-r.Color.Alpha)
			}
		}
		if covering != 1 || alpha < 0.39 || alpha > 0.41 {
			t.Fatalf("%s point (%.1f,%.1f) has %d fills and alpha %.3f, want 1 fill with alpha 0.40", label, x, y, covering, alpha)
		}
	}

	// Restored-session pane takes the non-terminal pal.workspace ground branch.
	session.restored = true
	var frame gfx.Canvas
	state.Paint(&frame, size)
	state.refreshWorkspaceViews()
	paneFrame := state.workspacePixelBounds(size)
	for i := range state.panes {
		pane := state.panes[i]
		if pane.Bounds.Width <= 0 || pane.Bounds.Height <= 0 || pane.SessionID != session.ID {
			continue
		}
		pr := pixelBounds(paneFrame, pane.Bounds)
		checkPanePoint("restored session pane", pr.X+8, pr.Y+pr.Height*0.5, frame)
	}
	session.restored = false

	// Split out an empty pane beside the terminal: empty split panes paint
	// pal.workspace (or newtab's pal.workspace) on their own body area.
	targetPane := state.deck.ActivePane(workspace)
	if _, err := state.deck.SplitInTab(workspace, targetPane, layoutcore.Horizontal); err != nil {
		t.Fatal(err)
	}
	state.syncInterfaceTransparency()
	frame = gfx.Canvas{}
	state.Paint(&frame, size)
	state.refreshWorkspaceViews()
	paneFrame = state.workspacePixelBounds(size)
	emptyChecked := 0
	for i := range state.panes {
		pane := state.panes[i]
		if pane.Bounds.Width <= 0 || pane.Bounds.Height <= 0 {
			continue
		}
		session, hasSession := state.sessionByIDPointer(pane.SessionID)
		if hasSession && state.paintsTerminalPane(session) {
			continue // terminal ground follows terminal transparency by design
		}
		pr := pixelBounds(paneFrame, pane.Bounds)
		// Sample inside the non-terminal pane's body ground, away from cards and bars.
		x, y := pr.X+8, pr.Y+infoBarHeight+20
		checkPanePoint("empty split pane body", x, y, frame)
		emptyChecked++
	}
	if emptyChecked == 0 {
		t.Fatal("split did not produce an empty pane")
	}
	state.deck.ActivateWorkspace(workspace)
}

func TestDetachedWindowsDoNotStackTitlebarGround(t *testing.T) {
	checkTitlebar := func(label string, size gfx.Size, paintFn func(*gfx.Canvas, gfx.Size)) {
		t.Helper()
		stackDepth := func() int {
			dialogPaintStack.Lock()
			defer dialogPaintStack.Unlock()
			return len(dialogPaintStack.states)
		}
		beforeDepth := stackDepth()
		var canvas gfx.Canvas
		for range 2 {
			canvas.Reset()
			paintFn(&canvas, size)
		}
		if afterDepth := stackDepth(); afterDepth != beforeDepth {
			t.Fatalf("%s: detached paint leaked dialog paint stack depth: before=%d after=%d", label, beforeDepth, afterDepth)
		}
		// Ground rectangle is the widest background band in the titlebar area.
		bestW := float32(0)
		groundAlpha := float32(0)
		for _, r := range canvas.Rectangles() {
			b := r.Bounds
			if b.Y == 0 && b.Height >= standaloneTitlebarHeight-1 && b.Height <= standaloneTitlebarHeight && b.Width > bestW && r.Color.Alpha > 0 {
				bestW = b.Width
				groundAlpha = r.Color.Alpha
			}
		}
		if bestW < size.Width*0.8 {
			t.Fatalf("%s: titlebar ground rectangle not found", label)
		}
		// Minimum cumulative rectangle alpha across interior X positions finds
		// bare ground between chips, labels and buttons (which have own fills).
		minAlpha := float32(2)
		for i := 1; i <= 9; i++ {
			x := size.Width * (0.3 + float32(i)*0.05)
			y := float32(13)
			alpha := float32(0)
			for _, r := range canvas.Rectangles() {
				b := r.Bounds
				if b.X <= x && b.X+b.Width >= x && b.Y <= y && b.Y+b.Height >= y {
					alpha = r.Color.Alpha + alpha*(1-r.Color.Alpha)
				}
			}
			if alpha < minAlpha {
				minAlpha = alpha
			}
		}
		if groundAlpha < 0.39 || groundAlpha > 0.41 || minAlpha < 0.39 || minAlpha > 0.41 {
			t.Fatalf("%s titlebar ground stacked: groundRectAlpha=%.3f minCumulativeAlpha=%.3f, want 0.40", label, groundAlpha, minAlpha)
		}
	}

	size := gfx.Size{Width: 1100, Height: 760}
	{
		state, _, w, _, _, _, _ := openSFTPWorkspaceFixture(t)
		state.options.TerminalTransparency = true
		state.options.DynamicWindowTransparency = true
		state.windowComposited.Store(true)
		state.chooseAppearanceMode(appearanceCustom)
		setInterfaceTransparencyForTest(state, 60)
		state.syncInterfaceTransparency()
		checkTitlebar("sftp detached", size, w.paintDetachedWindow)
	}
	{
		options := testOptions(t)
		options.TerminalTransparency = true
		options.DynamicWindowTransparency = true
		state := newTestState(t, options)
		state.windowComposited.Store(true)
		state.chooseAppearanceMode(appearanceCustom)
		setInterfaceTransparencyForTest(state, 60)
		state.syncInterfaceTransparency()
		mod, ok := sidePanelDetachable(sidePanelNotes)
		if !ok {
			t.Fatal("notes panel is not detachable")
		}
		w := &detachedPanelWindow{owner: state, panel: sidePanelNotes, module: mod}
		checkTitlebar("detached panel window", size, w.paint)
	}
}

func TestInterfaceTransparencyOverPictureWithoutDesktopComposition(t *testing.T) {
	state, _, _, _ := liveSession(t)
	// Host cannot composite windows over desktop (web/GTK or disabled composition).
	state.options.TerminalTransparency = false
	state.options.DynamicWindowTransparency = false
	state.windowComposited.Store(false)
	state.chooseAppearanceMode(appearanceCustom)
	state.bg.set, state.bg.disabled, state.bg.pix = true, false, make([]byte, 4*4*4)
	state.bg.width, state.bg.height, state.bg.id = 4, 4, 1
	if !state.showsBackground() {
		t.Fatal("expected background picture to be showing in-canvas")
	}
	setInterfaceTransparencyForTest(state, 40)
	state.syncInterfaceTransparency()
	if state.effectiveInterfaceTransparency() != 40 {
		t.Fatalf("picture-backed effective transparency = %d, want 40", state.effectiveInterfaceTransparency())
	}
	if got := state.pal.workspace.Alpha; got < 0.59 || got > 0.61 {
		t.Fatalf("surface alpha over picture = %.3f, want 0.60", got)
	}
	config := state.WindowConfig(app.Config{WindowMode: app.WindowCustomTitlebar})
	if config.Transparent || config.WindowTransparency != nil {
		t.Fatal("picture-backed interface transparency must not request native desktop composition")
	}
	// Interface blur does not run for picture ground without desktop composition.
	state.interfaceBlur.Value = 30
	if config.WindowBlur != nil && config.WindowBlur().Radius != 0 {
		t.Fatalf("native blur radius over picture without composition = %d, want 0", config.WindowBlur().Radius)
	}

	// Removing the picture restores the composition guard.
	state.bg.set = false
	state.syncInterfaceTransparency()
	if state.effectiveInterfaceTransparency() != 0 || state.pal.workspace.Alpha != 1 {
		t.Fatalf("removing picture did not restore opaque fallback: eff=%d alpha=%v", state.effectiveInterfaceTransparency(), state.pal.workspace.Alpha)
	}
}

func TestShellGroundCornersMatchRoundedCardArcs(t *testing.T) {
	options := testOptions(t)
	options.TerminalTransparency = true
	options.DynamicWindowTransparency = true
	state := newTestState(t, options)
	state.windowComposited.Store(true)
	state.chooseAppearanceMode(appearanceCustom)
	setInterfaceTransparencyForTest(state, 60)
	size := gfx.Size{Width: 1400, Height: 1000}

	checkCards := func(label string) {
		t.Helper()
		state.Paint(&gfx.Canvas{}, size) // sync window layout geometry (viewport etc.)
		var ground gfx.Canvas
		state.paintShellGroundGaps(&ground, size)
		cards := state.shellRoundedCards(size)
		if len(cards) == 0 {
			t.Fatalf("%s: no rounded shell cards found", label)
		}
		coverInfo := func(x, y float32) (maxAlpha float32, count int) {
			insideTri := func(tri gfx.Triangle) bool {
				p := [3]gfx.Point{tri.Points[0], tri.Points[1], tri.Points[2]}
				cross := func(a, b, c gfx.Point) float32 { return (b.X-a.X)*(c.Y-a.Y) - (b.Y-a.Y)*(c.X-a.X) }
				d1, d2, d3 := cross(p[0], p[1], gfx.Point{X: x, Y: y}), cross(p[1], p[2], gfx.Point{X: x, Y: y}), cross(p[2], p[0], gfx.Point{X: x, Y: y})
				return !(d1 < 0 || d2 < 0 || d3 < 0) || !(d1 > 0 || d2 > 0 || d3 > 0)
			}
			consider := func(a float32) {
				count++
				if a > maxAlpha {
					maxAlpha = a
				}
			}
			for _, r := range ground.Rectangles() {
				b := r.Bounds
				if x >= b.X && x <= b.X+b.Width && y >= b.Y && y <= b.Y+b.Height {
					consider(r.Color.Alpha)
				}
			}
			for _, tri := range ground.Triangles() {
				if insideTri(tri) {
					consider(tri.Color.Alpha)
				}
			}
			return maxAlpha, count
		}
		for _, card := range cards {
			r, rad := card.rect, card.rad
			corners := [4][4]float32{
				{r.X, r.Y, 1, 1},
				{r.X + r.Width, r.Y, -1, 1},
				{r.X, r.Y + r.Height, 1, -1},
				{r.X + r.Width, r.Y + r.Height, -1, -1},
			}
			for _, c := range corners {
				// Just outside the circle arc -> shell ground alone at alpha 0.40.
				ox, oy := c[0]+c[2]*1.5, c[1]+c[3]*1.5
				// Inside the circle arc -> card fill paints there, shell ground must be 0.
				ix, iy := c[0]+c[2]*rad*0.3, c[1]+c[3]*rad*0.3
				maxA, nOutside := coverInfo(ox, oy)
				if nOutside == 0 || maxA < 0.39 || maxA > 0.41 {
					t.Fatalf("%s corner outside arc (%.1f,%.1f) shell coverage count=%d maxAlpha=%.3f, want covered at alpha 0.40", label, ox, oy, nOutside, maxA)
				}
				if _, nInside := coverInfo(ix, iy); nInside != 0 {
					t.Fatalf("%s corner inside arc (%.1f,%.1f) has %d shell ground primitives (would stack under card)", label, ix, iy, nInside)
				}
			}
		}
	}

	state.openSettingsCategory(settingsAppearance)
	checkCards("settings")
	state.setAIPanelOpen(true)
	checkCards("settings with section assistant")
	state.setAIPanelOpen(false)
	state.appNavigation.hide = true
	checkCards("hidden navigation")
}

func dialogScrimAlphaAt(canvas *gfx.Canvas, x, y float32) float32 {
	alpha := float32(0)
	apply := func(a float32) {
		alpha = a + alpha*(1-a)
	}
	for _, r := range sortedLayerRects(canvas.Rectangles()) {
		b := r.Bounds
		if r.Layer >= dialogLayer && r.Color.Alpha > 0.44 && r.Color.Red == 0 && r.Color.Green == 0 && r.Color.Blue == 0 &&
			x >= b.X && x <= b.X+b.Width && y >= b.Y && y <= b.Y+b.Height {
			apply(r.Color.Alpha)
		}
	}
	for _, tr := range canvas.Triangles() {
		if tr.Layer >= dialogLayer && !tr.Shaded && tr.Color.Alpha > 0.44 && tr.Color.Red == 0 && tr.Color.Green == 0 && tr.Color.Blue == 0 &&
			pointInWorkTriangle(x, y, tr) {
			apply(tr.Color.Alpha)
		}
	}
	return alpha
}

func pointInWorkTriangle(px, py float32, t gfx.Triangle) bool {
	ax, ay := t.Points[0].X, t.Points[0].Y
	bx, by := t.Points[1].X, t.Points[1].Y
	cx, cy := t.Points[2].X, t.Points[2].Y
	d := (by-cy)*(ax-cx) + (cx-bx)*(ay-cy)
	if d == 0 {
		return false
	}
	l1 := ((by-cy)*(px-cx) + (cx-bx)*(py-cy)) / d
	l2 := ((cy-ay)*(px-cx) + (ax-cx)*(py-cy)) / d
	l3 := 1 - l1 - l2
	return l1 >= 0 && l2 >= 0 && l3 >= 0
}

func abs32f(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func TestDialogsRevealWindowContentBelowNotDesktop(t *testing.T) {
	for _, terminal := range []bool{false, true} {
		name := "settings shell"
		if terminal {
			name = "terminal pane"
		}
		t.Run(name, func(t *testing.T) {
			options := testOptions(t)
			options.TerminalTransparency = true
			options.DynamicWindowTransparency = true
			state := newTestState(t, options)
			state.windowComposited.Store(true)
			state.chooseAppearanceMode(appearanceCustom)
			setInterfaceTransparencyForTest(state, 60)
			state.syncInterfaceTransparency()
			if terminal {
				state.setActiveSection(sectionTerminal)
			}
			state.openCommandPalette()
			size := gfx.Size{Width: 1400, Height: 1000}
			var canvas gfx.Canvas
			for range 3 {
				canvas.Reset()
				state.Paint(&canvas, size)
			}
			rects := canvas.Rectangles()
			cardFound := false
			var card gfx.Rect
			for _, r := range rects {
				if r.Layer >= dialogLayer && r.Color.Alpha > 0.39 && r.Color.Alpha < 0.41 &&
					r.Bounds.Width == commandPaletteWidth && r.Color.Red == state.theme.Popover.Red {
					cardFound = true
					card = r.Bounds
				}
			}
			if !cardFound {
				t.Fatalf("palette card fill at alpha 0.40 not found")
			}
			cx, cy := card.X+card.Width/2, card.Y+card.Height*0.75
			// Lower window layer still paints under the card (no cutout to desktop).
			underlying := false
			scrimUnderCard := false
			for _, r := range rects {
				b := r.Bounds
				if cx < b.X || cx > b.X+b.Width || cy < b.Y || cy > b.Y+b.Height {
					continue
				}
				if r.Layer < dialogLayer && r.Color.Alpha > 0 {
					underlying = true
				}
				if r.Layer >= dialogLayer && r.Color.Alpha >= 0.45 && r.Color.Red == 0 && r.Color.Green == 0 && r.Color.Blue == 0 {
					scrimUnderCard = true
				}
			}
			if !underlying {
				t.Fatal("lower window ground was removed under dialog; desktop would show directly")
			}
			if scrimUnderCard {
				t.Fatal("black scrim painted under the dialog card interior")
			}
			// Corner pockets between bounding box and rounded arc must be covered
			// once by scrim, while interior arc points get zero scrim.
			rad := state.Theme().Metrics.RadiusSurface
			cornerSpecs := [4][4]float32{
				{card.X, card.Y, 1, 1},
				{card.X + card.Width, card.Y, -1, 1},
				{card.X, card.Y + card.Height, 1, -1},
				{card.X + card.Width, card.Y + card.Height, -1, -1},
			}
			for _, cs := range cornerSpecs {
				ox, oy, ux, uy := cs[0], cs[1], cs[2], cs[3]
				outX, outY := ox+ux*rad*0.07, oy+uy*rad*0.23
				inX, inY := ox+ux*rad*0.82, oy+uy*rad*0.91
				if got := dialogScrimAlphaAt(&canvas, outX, outY); got < 0.49 || got > 0.51 {
					t.Fatalf("corner pocket (%.1f,%.1f) scrim alpha = %.3f, want 0.50 (no un-scrimmed ghost wedge)", outX, outY, got)
				}
				if got := dialogScrimAlphaAt(&canvas, inX, inY); got > 0.001 {
					t.Fatalf("inside rounded corner (%.1f,%.1f) scrim alpha = %.3f, want 0", inX, inY, got)
				}
			}

			// Local proxy uses the same dialog hook: also single 0.40 fill over lower window content.
			state.closeModal()
			state.localProxyUI.session = state.activeSessionID
			state.modal = modalLocalProxy
			for range 2 {
				canvas.Reset()
				state.Paint(&canvas, size)
			}
			vp := gfx.Rect{Width: size.Width, Height: size.Height}
			bodyH := min(state.localProxyContentHeight(state.localProxySnapshot(state.localProxySession())), max(float32(180), vp.Height-210))
			lpLayout := dialogContentRect(&canvas, state.Theme(), vp, 520, state.localProxyServerText(state.localProxySession()), bodyH)
			lpFill := false
			lpScrim := false
			for _, r := range canvas.Rectangles() {
				b := r.Bounds
				if r.Layer >= dialogLayer && r.Bounds == lpLayout.Content && abs32f(r.Color.Alpha-0.4) < 0.01 {
					lpFill = true
				}
				midX, midY := lpLayout.Content.X+lpLayout.Content.Width/2, lpLayout.Content.Y+lpLayout.Content.Height-12
				if r.Layer >= dialogLayer && midX >= b.X && midX <= b.X+b.Width && midY >= b.Y && midY <= b.Y+b.Height && r.Color.Alpha >= 0.45 && r.Color.Red == 0 {
					lpScrim = true
				}
			}
			if !lpFill || lpScrim {
				t.Fatalf("local proxy fillFound=%v scrimInside=%v, want true/false", lpFill, lpScrim)
			}
		})
	}
}

func TestDockedMonitorUsesPassedGroundWithoutFooterStacking(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session := state.contextSession()
	if session == nil {
		t.Fatal("context session missing")
	}
	session.stats = &remoteStatsView{}
	session.stats.panel.count = 2
	if !monitorShowsBody(session) {
		t.Fatal("expected monitorShowsBody true for fixture")
	}
	bounds := gfx.Rect{X: 0, Y: 0, Width: 300, Height: 500}
	ground := gfx.Color{Red: 0.3, Green: 0.35, Blue: 0.4, Alpha: 0.4}
	var canvas gfx.Canvas
	state.paintMonitorSurfaceWithBackground(&canvas, bounds, true, ground)

	footerPoint := gfx.Point{X: bounds.X + bounds.Width/2, Y: bounds.Y + bounds.Height - 12}
	footerRects := 0
	groundFound := false
	for _, r := range canvas.Rectangles() {
		b := r.Bounds
		if b == bounds && r.Color == ground {
			groundFound = true
		}
		if r.Color.Alpha > 0 && footerPoint.X >= b.X && footerPoint.X <= b.X+b.Width && footerPoint.Y >= b.Y && footerPoint.Y <= b.Y+b.Height {
			footerRects++
		}
	}
	if !groundFound {
		t.Fatal("monitor panel did not paint the background color passed by caller")
	}
	if footerRects != 1 {
		t.Fatalf("footer band covered by %d background rects, want 1 (no stacked footer fill)", footerRects)
	}
}

func TestSideFilePanelGroundFadesWithGlobalWallpaper(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.chooseAppearanceMode(appearanceCustom)
	state.bg.set, state.bg.disabled, state.bg.pix = true, false, make([]byte, 4*4*4)
	state.bg.width, state.bg.height, state.bg.id = 4, 4, 1
	state.bg.global = true
	state.bg.visibility.Value = 80
	state.chrome.shellBackdrop = true
	if !state.showsGlobalBackground() {
		t.Fatal("expected global background showing")
	}
	got := state.sideFilePanelGround()
	want := state.wallpaperSurface(state.pal.workspace)
	if math.Abs(float64(got.Alpha-want.Alpha)) > 0.001 {
		t.Fatalf("sideFilePanelGround alpha = %.3f, want wallpaperSurface alpha %.3f", got.Alpha, want.Alpha)
	}
	if got.Alpha >= state.pal.workspace.Alpha {
		t.Fatalf("side files panel ground alpha %.3f did not fade below raw workspace alpha %.3f", got.Alpha, state.pal.workspace.Alpha)
	}
}

func TestPictureBackdropKeepsPassThroughPanelTint(t *testing.T) {
	state, _, _, _ := openTestSFTP(t)
	state.options.TerminalTransparency = true
	state.options.DynamicWindowTransparency = true
	state.windowComposited.Store(true)
	state.chooseAppearanceMode(appearanceCustom)
	state.bg.set, state.bg.disabled = false, false
	setInterfaceTransparencyForTest(state, 60)
	state.syncInterfaceTransparency()
	surface := state.pal.workspace
	if got := state.interfaceGroundPassthrough(surface); got.Alpha != 0 {
		t.Fatalf("without picture pass-through alpha = %v, want 0", got.Alpha)
	}

	// With a background picture showing on the terminal page, shell ground gaps are
	// skipped, so pass-through surfaces must keep their own scaled tint over picture.
	state.bg.set, state.bg.pix = true, make([]byte, 4*4*4)
	state.bg.width, state.bg.height, state.bg.id = 4, 4, 1
	state.syncInterfaceTransparency()
	if !state.showsBackground() {
		t.Fatal("expected background picture showing on terminal page")
	}
	got := state.interfaceGroundPassthrough(surface)
	if got.Alpha < surface.Alpha-0.001 || got.Alpha > surface.Alpha+0.001 || got.Alpha < 0.39 || got.Alpha > 0.41 {
		t.Fatalf("over picture pass-through alpha = %.3f, want single surface alpha %.3f (~0.40)", got.Alpha, surface.Alpha)
	}
}

func TestRemoteToolsStripsDoNotStackDuplicateFills(t *testing.T) {
	state, source, _, _ := openTestSFTP(t)
	state.options.TerminalTransparency = true
	state.options.DynamicWindowTransparency = true
	state.windowComposited.Store(true)
	state.chooseAppearanceMode(appearanceCustom)
	setInterfaceTransparencyForTest(state, 60)
	state.syncInterfaceTransparency()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := &remoteToolsWindow{owner: state, group: state.options.Group, connection: source.conn, mode: remoteModeProcesses, ctx: ctx, cancel: cancel}
	w.session.ID = source.ID
	w.bind(state, source)
	w.ui.language, w.ui.messages = state.language, state.messages
	w.ui.appearance, w.ui.pal, w.ui.theme = state.appearance, state.pal, state.theme
	w.ui.modal, w.ui.activeSessionID, w.ui.remoteWindow = modalRemoteTools, source.ID, w
	w.ui.remote = remoteToolsView{session: source.ID, title: source.Title, mode: remoteModeProcesses, tab: remoteProcesses, sort: state.remote.sort, serial: 1, columnWidths: &state.remoteColumnWidths, shellCustomLast: state.remote.shellCustomLast}

	stackDepth := func() int {
		dialogPaintStack.Lock()
		defer dialogPaintStack.Unlock()
		return len(dialogPaintStack.states)
	}
	beforeDepth := stackDepth()
	size := gfx.Size{Width: 1240, Height: 800}
	var canvas gfx.Canvas
	for range 3 {
		canvas.Reset()
		w.paint(&canvas, size)
	}
	if afterDepth := stackDepth(); afterDepth != beforeDepth {
		t.Fatalf("remote tools paint leaked dialog paint stack depth: before=%d after=%d", beforeDepth, afterDepth)
	}
	for _, r := range canvas.Rectangles() {
		if r.Color.Alpha <= 0 || (r.Radius != 7 && r.Radius != 8 && r.Radius != 9) || r.Bounds.Height < 28 || r.Bounds.Height > 36 || r.Bounds.Width < 100 {
			continue
		}
		count := 0
		for _, other := range canvas.Rectangles() {
			if other.Color.Alpha > 0 && other.Bounds == r.Bounds && other.Radius == r.Radius {
				count++
			}
		}
		if count > 1 {
			t.Fatalf("strip rect %+v radius %.1f has %d stacked full-size fills, want 1", r.Bounds, r.Radius, count)
		}
	}
}

func TestDialogPresenceTransitionRunsWithInterfaceTransparency(t *testing.T) {
	options := testOptions(t)
	options.TerminalTransparency = true
	options.DynamicWindowTransparency = true
	state := newTestState(t, options)
	state.windowComposited.Store(true)
	state.chooseAppearanceMode(appearanceCustom)
	setInterfaceTransparencyForTest(state, 60)
	state.syncInterfaceTransparency()
	state.theme.Transition.Duration = 120 * time.Millisecond
	state.openCommandPalette()

	clockNow := 1000 * time.Millisecond
	var canvas gfx.Canvas
	canvas.SetClock(func() time.Duration { return clockNow })
	size := gfx.Size{Width: 1400, Height: 1000}
	cardAlpha := func() float32 {
		canvas.Reset()
		canvas.BeginFrame()
		state.Paint(&canvas, size)
		canvas.EndFrame()
		var lastAlpha float32 = -1
		var lastOrder uint32
		for _, r := range canvas.Rectangles() {
			if r.Bounds.Width == commandPaletteWidth && math.Abs(float64(r.Color.Red-state.theme.Popover.Red)) < 0.005 {
				if lastAlpha < 0 || r.Order >= lastOrder {
					lastAlpha, lastOrder = r.Color.Alpha, r.Order
				}
			}
		}
		return lastAlpha
	}
	first := cardAlpha()
	if first < 0 || first >= 0.39 {
		t.Fatalf("dialog first fade-in frame alpha = %.3f, want below 0.40 (presence fade active)", first)
	}
	clockNow += 25 * time.Millisecond
	mid := cardAlpha()
	if mid <= first || mid >= 0.39 {
		t.Fatalf("dialog mid fade-in alpha = %.3f (first %.3f), want increasing and below 0.40", mid, first)
	}
	clockNow += 500 * time.Millisecond
	settled := cardAlpha()
	if settled < 0.39 || settled > 0.41 {
		t.Fatalf("dialog settled alpha = %.3f, want 0.40 after presence fade completes", settled)
	}
	if canvas.Animating() {
		t.Fatal("canvas still animating after dialog presence transition duration elapsed")
	}
}

func TestMenusAndSelectPanelsMatchInterfaceTransparency(t *testing.T) {
	for _, transparency := range []int{60, 0} {
		wantAlpha := 1 - float32(transparency)/100
		options := testOptions(t)
		options.TerminalTransparency = true
		options.DynamicWindowTransparency = true
		state := newTestState(t, options)
		state.windowComposited.Store(true)
		state.chooseAppearanceMode(appearanceCustom)
		setInterfaceTransparencyForTest(state, transparency)
		state.syncInterfaceTransparency()
		size := gfx.Size{Width: 1400, Height: 1000}
		popover := state.theme.Popover

		t.Run(fmt.Sprintf("menu %d%%", transparency), func(t *testing.T) {
			pop := pushDialogPaintState(state)
			defer pop()
			menuOpen := true
			page := ui.NewPage(ui.PageConfig{Tree: &tree, Root: "test-menu-transparency", Theme: &state.theme})
			view := func() {
				anchor := ui.Row().Absolute().Left(120).Top(120).Width(140).Height(34)
				ui.Menu(anchor, &menuOpen, func(m *ui.MenuItems) {
					m.Item("Alpha item")
					m.Item("Beta item")
					m.Item("Gamma item")
				})
			}
			var canvas gfx.Canvas
			for range 3 {
				canvas.Reset()
				page.Draw(&canvas, gfx.Rect{Width: size.Width, Height: size.Height}, view)
			}
			checkPopupPanelFill(t, canvas.Rectangles(), popover, wantAlpha)
		})

		t.Run(fmt.Sprintf("select %d%%", transparency), func(t *testing.T) {
			pop := pushDialogPaintState(state)
			defer pop()
			choice := "One"
			choices := []string{"One", "Two", "Three"}
			triggerID := gfx.Item(987654)
			page := ui.NewPage(ui.PageConfig{Tree: &tree, Root: "test-select-transparency", Theme: &state.theme})
			view := func() {
				ui.Row().Pad(20).Children(func() {
					ui.Select(&choice, choices, func(s string) string { return s }, ui.WithID(triggerID)).Width(200)
				})
			}
			var canvas gfx.Canvas
			for range 2 {
				canvas.Reset()
				page.Draw(&canvas, gfx.Rect{Width: size.Width, Height: size.Height}, view)
			}
			canvas.Reset()
			canvas.BeginEventPass(triggerID, gfx.ClickInfo{})
			page.Draw(&canvas, gfx.Rect{Width: size.Width, Height: size.Height}, view)
			canvas.EndEventPass()
			for range 3 {
				canvas.Reset()
				page.Draw(&canvas, gfx.Rect{Width: size.Width, Height: size.Height}, view)
			}
			checkPopupPanelFill(t, canvas.Rectangles(), popover, wantAlpha)
		})
	}
}

func checkPopupPanelFill(t *testing.T, rects []gfx.Rectangle, popover gfx.Color, wantAlpha float32) {
	t.Helper()
	found := false
	for _, r := range rects {
		if math.Abs(float64(r.Color.Red-popover.Red)) < 0.005 &&
			math.Abs(float64(r.Color.Green-popover.Green)) < 0.005 &&
			math.Abs(float64(r.Color.Blue-popover.Blue)) < 0.005 &&
			math.Abs(float64(r.Color.Alpha-wantAlpha)) < 0.02 && r.Radius > 0 {
			found = true
			// Inner fill rectangle must have been cleared so nothing double-stacks.
			for _, other := range rects {
				if other.Color.Alpha <= 0 {
					continue
				}
				if math.Abs(float64(other.Bounds.X-(r.Bounds.X+1))) < 0.01 &&
					math.Abs(float64(other.Bounds.Y-(r.Bounds.Y+1))) < 0.01 &&
					other.Bounds.Width < r.Bounds.Width && other.Radius < r.Radius && other.Radius > 0 {
					t.Fatalf("popup panel still has inner stacked fill %+v under/inside %+v", other.Bounds, r.Bounds)
				}
			}
		}
	}
	if !found {
		t.Fatalf("no popup panel fill with alpha %.2f and popover RGB found in %d rects", wantAlpha, len(rects))
	}
}

func sortedLayerRects(rects []gfx.Rectangle) []gfx.Rectangle {
	out := append([]gfx.Rectangle(nil), rects...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Layer != out[j].Layer {
			return out[i].Layer < out[j].Layer
		}
		return out[i].Order < out[j].Order
	})
	return out
}

func rectStackAlphaAt(rects []gfx.Rectangle, x, y float32) float32 {
	alpha := float32(0)
	for _, r := range sortedLayerRects(rects) {
		b := r.Bounds
		if r.Color.Alpha > 0 && x >= b.X && x <= b.X+b.Width && y >= b.Y && y <= b.Y+b.Height {
			alpha = r.Color.Alpha + alpha*(1-r.Color.Alpha)
		}
	}
	return alpha
}

func TestMuxPanelMatchesInterfaceTransparencyGround(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.TerminalTransparency = true
	state.options.DynamicWindowTransparency = true
	state.windowComposited.Store(true)
	state.chooseAppearanceMode(appearanceCustom)
	setInterfaceTransparencyForTest(state, 60)
	state.syncInterfaceTransparency()
	state.toggleMuxPanel()
	state.setActiveSection(sectionTerminal)
	size := gfx.Size{Width: 1400, Height: 1000}
	var canvas gfx.Canvas
	for range 3 {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
	bounds, ok := state.muxPanelBounds()
	if !ok {
		t.Fatal("mux panel bounds not available")
	}
	rects := canvas.Rectangles()
	// Sample the lower body area (below header, tabs, search and loading notice).
	region := gfx.Rect{X: bounds.X + 16, Y: bounds.Y + bounds.Height*0.4, Width: bounds.Width - 40, Height: bounds.Height * 0.5}
	near, total := 0, 0
	for x := region.X; x <= region.X+region.Width; x += 8 {
		for y := region.Y; y <= region.Y+region.Height; y += 8 {
			total++
			if a := rectStackAlphaAt(rects, x, y); a >= 0.39 && a <= 0.41 {
				near++
			}
		}
	}
	if total == 0 || float64(near)/float64(total) < 0.85 {
		t.Fatalf("mux panel body ground at alpha 0.40 = %d/%d samples, want >=85%%", near, total)
	}
}

func TestRemoteLogsBoxFollowsInterfaceTransparency(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.TerminalTransparency = true
	state.options.DynamicWindowTransparency = true
	state.windowComposited.Store(true)
	state.chooseAppearanceMode(appearanceCustom)
	setInterfaceTransparencyForTest(state, 60)
	state.syncInterfaceTransparency()
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok {
		t.Fatal("session not found")
	}
	session.remoteLogs = &remoteLogView{follow: true, height: 360, pathSplit: ui.SplitterState{Pos: 280}}
	state.setActiveSection(sectionTerminal)
	size := gfx.Size{Width: 1400, Height: 1000}
	var canvas gfx.Canvas
	for range 3 {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
	var boxRect gfx.Rect
	for _, h := range canvas.Hits() {
		if h.ID == hitRemoteLogOutput {
			boxRect = h.Bounds
		}
	}
	if boxRect.Width <= 0 || boxRect.Height <= 0 {
		t.Fatal("remote log output box not laid out")
	}
	inner := boxRect.Inset(gfx.All(10))
	minAlpha := float32(2)
	for x := inner.X; x <= inner.X+inner.Width; x += max(inner.Width/10, 1) {
		for y := inner.Y; y <= inner.Y+inner.Height; y += max(inner.Height/6, 1) {
			if a := rectStackAlphaAt(canvas.Rectangles(), x, y); a < minAlpha {
				minAlpha = a
			}
		}
	}
	if minAlpha < 0.39 || minAlpha > 0.41 {
		t.Fatalf("remote log box minimum ground alpha = %.3f, want 0.40 (no opaque black backing)", minAlpha)
	}
}

func TestMonitorBlocksAndTranslucentBorderSingleFill(t *testing.T) {
	options := testOptions(t)
	options.TerminalTransparency = true
	options.DynamicWindowTransparency = true
	state := newTestState(t, options)
	state.chooseAppearanceMode(appearanceCustom)
	setInterfaceTransparencyForTest(state, 60)
	state.windowComposited.Store(true)
	state.syncInterfaceTransparency()
	c := state.pal.surface
	if got := state.monitorBlockGround(c); got.Alpha != 0 {
		t.Fatalf("monitor block ground under transparency = %+v, want alpha 0 pass-through", got)
	}
	setInterfaceTransparencyForTest(state, 0)
	state.syncInterfaceTransparency()
	if got := state.monitorBlockGround(c); got != c {
		t.Fatalf("opaque mode changed monitor block color: %+v", got)
	}

	var canvas gfx.Canvas
	border := gfx.Color{Red: 0.2, Green: 0.3, Blue: 0.4, Alpha: 0.4}
	fill := gfx.Color{Red: 0.1, Green: 0.1, Blue: 0.1, Alpha: 0.4}
	paintRoundedBorder(&canvas, gfx.Rect{Width: 100, Height: 60}, 8, 1, border, fill)
	for _, r := range canvas.Rectangles() {
		if r.Color == border {
			t.Fatalf("translucent RoundedBorder helper still painted a border backing rectangle: %+v", r)
		}
	}
}

func TestRemoteToolsWindowSingleBodyGround(t *testing.T) {
	state, source, _, _ := openTestSFTP(t)
	state.options.TerminalTransparency = true
	state.options.DynamicWindowTransparency = true
	state.windowComposited.Store(true)
	state.chooseAppearanceMode(appearanceCustom)
	setInterfaceTransparencyForTest(state, 60)
	state.syncInterfaceTransparency()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := &remoteToolsWindow{owner: state, group: state.options.Group, connection: source.conn, mode: remoteModeProcesses, ctx: ctx, cancel: cancel}
	w.session.ID = source.ID
	w.bind(state, source)
	w.ui.language, w.ui.messages = state.language, state.messages
	w.ui.appearance, w.ui.pal, w.ui.theme = state.appearance, state.pal, state.theme
	w.ui.modal, w.ui.activeSessionID, w.ui.remoteWindow = modalRemoteTools, source.ID, w
	w.ui.remote = remoteToolsView{session: source.ID, title: source.Title, mode: remoteModeProcesses, tab: remoteProcesses, sort: state.remote.sort, serial: 1, columnWidths: &state.remoteColumnWidths, shellCustomLast: state.remote.shellCustomLast}
	size := gfx.Size{Width: 1240, Height: 800}
	var canvas gfx.Canvas
	for range 2 {
		canvas.Reset()
		w.paint(&canvas, size)
	}
	// Use sorted rects helper for stacking alpha at bare ground points.
	for _, y := range []float32{14, 400, 785} {
		minAlpha := float32(2)
		for x := float32(40); x < size.Width-40; x += 40 {
			alpha := float32(0)
			for _, r := range sortedLayerRects(canvas.Rectangles()) {
				b := r.Bounds
				if r.Color.Alpha > 0 && x >= b.X && x <= b.X+b.Width && y >= b.Y && y <= b.Y+b.Height {
					alpha = r.Color.Alpha + alpha*(1-r.Color.Alpha)
				}
			}
			if alpha < minAlpha {
				minAlpha = alpha
			}
		}
		if minAlpha < 0.39 || minAlpha > 0.41 {
			t.Fatalf("remote tools window y=%v minimum ground alpha = %.3f, want 0.40", y, minAlpha)
		}
	}
}
