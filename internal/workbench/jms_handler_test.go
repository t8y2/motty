package workbench

import (
	"errors"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
)

// The jms:// row reflects the system's handler, and taking it over records the
// previous handler so a later release can put it back, surviving a restart.
func TestJMSHandlerSettingTakesOverAndRemembersPrevious(t *testing.T) {
	_, options := newWorld(t)
	route := app.SchemeRoute{
		Handler:     "com.jumpserver.client",
		Association: "viva-assoc:com.jumpserver.client",
	}
	var claimed, released int
	var releasedTo string
	options.DefaultSchemeRoute = func(string) (app.SchemeRoute, error) { return route, nil }
	options.ClaimSchemeHandler = func(string) error {
		claimed++
		route = app.SchemeRoute{ThisApp: true}
		return nil
	}
	options.ReleaseSchemeHandler = func(_, previous string) error {
		released++
		releasedTo = previous
		route = app.SchemeRoute{Handler: "com.jumpserver.client", Association: previous}
		return nil
	}

	state := newTestState(t, options)
	openGeneralSettings(state)
	_, texts := paintedTexts(state)
	if !contains(texts, state.messages.Tools.GeneralJMSHandler) {
		t.Fatalf("no jms handler row: %q", texts)
	}
	if !contains(texts, state.messages.Tools.GeneralJMSHandlerOther) {
		t.Fatalf("the current handler was not shown: %q", texts)
	}
	for _, text := range texts {
		if text == state.messages.Tools.GeneralJMSHandlerThisApp {
			t.Fatalf("the switch claimed to handle it before being turned on: %q", texts)
		}
	}

	state.Click(hitSettingsJMSHandlerToggle)
	if claimed != 1 || !state.jmsHandlerThisApp || state.jmsHandlerPrevious != "viva-assoc:com.jumpserver.client" {
		t.Fatalf("after claim: claimed %d, thisApp %v, previous %q", claimed, state.jmsHandlerThisApp, state.jmsHandlerPrevious)
	}
	state.Close()

	again := newTestState(t, options)
	openGeneralSettings(again)
	paintedTexts(again) // painting the General page reads the current handler
	if again.jmsHandlerPrevious != "viva-assoc:com.jumpserver.client" || !again.jmsHandlerThisApp {
		t.Fatalf("after restart: previous %q, thisApp %v", again.jmsHandlerPrevious, again.jmsHandlerThisApp)
	}
	again.Click(hitSettingsJMSHandlerToggle)
	if released != 1 || releasedTo != "viva-assoc:com.jumpserver.client" || again.jmsHandlerThisApp {
		t.Fatalf("after release: released %d to %q, thisApp %v", released, releasedTo, again.jmsHandlerThisApp)
	}
	again.Close()
}

// A failed claim or release leaves the switch unchanged and surfaces both a
// visible toast and an inline explanation on the General settings page.
func TestJMSHandlerSettingShowsVisibleNoticeOnClaimAndReleaseErrors(t *testing.T) {
	t.Run("claim error", func(t *testing.T) {
		_, options := newWorld(t)
		options.DefaultSchemeRoute = func(string) (app.SchemeRoute, error) {
			return app.SchemeRoute{Handler: "com.jumpserver.client"}, nil
		}
		options.ClaimSchemeHandler = func(string) error { return errors.New("permission denied") }
		options.ReleaseSchemeHandler = func(string, string) error { return nil }

		state := newTestState(t, options)
		state.jmsHandlerPrevious = "existing.handler"
		openGeneralSettings(state)
		state.Click(hitSettingsJMSHandlerToggle)
		if state.jmsHandlerThisApp || state.jmsHandlerPrevious != "existing.handler" {
			t.Fatalf("failed claim changed state: thisApp=%v previous=%q", state.jmsHandlerThisApp, state.jmsHandlerPrevious)
		}
		if len(state.fileNotices.items) != 1 || state.fileNotices.items[0].kind != components.ToastError ||
			!strings.Contains(state.fileNotices.items[0].detail, "permission denied") {
			t.Fatalf("failed claim left no visible error toast: %+v", state.fileNotices.items)
		}
		_, texts := paintedTexts(state)
		if !containsSubstring(texts, "permission denied") {
			t.Fatalf("failed claim left no inline explanation in General settings: %q", texts)
		}

		// Switching language updates the inline explanation dynamically.
		state.setLanguage(i18n.Chinese)
		_, zhTexts := paintedTexts(state)
		if !containsSubstring(zhTexts, "无法更改 jms:// 链接的默认应用") {
			t.Fatalf("language change did not localize inline error: %q", zhTexts)
		}
	})

	t.Run("release error", func(t *testing.T) {
		_, options := newWorld(t)
		options.DefaultSchemeRoute = func(string) (app.SchemeRoute, error) { return app.SchemeRoute{ThisApp: true}, nil }
		options.ClaimSchemeHandler = func(string) error { return nil }
		options.ReleaseSchemeHandler = func(string, string) error { return errors.New("denied") }

		state := newTestState(t, options)
		openGeneralSettings(state)
		state.Click(hitSettingsJMSHandlerToggle)
		if !state.jmsHandlerThisApp || !strings.Contains(state.status, "denied") {
			t.Fatalf("a failed release was shown as done: thisApp %v, status %q", state.jmsHandlerThisApp, state.status)
		}
		if len(state.fileNotices.items) != 1 || state.fileNotices.items[0].kind != components.ToastError ||
			!strings.Contains(state.fileNotices.items[0].detail, "denied") {
			t.Fatalf("a failed release left no visible error toast: %+v", state.fileNotices.items)
		}
		_, texts := paintedTexts(state)
		if !containsSubstring(texts, "denied") {
			t.Fatalf("a failed release left no inline explanation: %q", texts)
		}
	})
}

// When ClaimSchemeHandler returns nil yet the OS keeps another application as
// the effective handler (for instance Windows Capabilities/UserChoice), Motty
// must not stay silent: it preserves the prior state, announces a visible
// notice, and reconciles automatically once the OS handler changes.
func TestJMSHandlerSettingWarnsAndReconcilesWhenOSKeepsOtherHandler(t *testing.T) {
	_, options := newWorld(t)
	route := app.SchemeRoute{
		Handler:     `D:\Program Files\Netcatty\Netcatty.exe`,
		Association: `viva-win-assoc:{"v":1,"handler":"D:\\Program Files\\Netcatty\\Netcatty.exe"}`,
	}
	options.DefaultSchemeRoute = func(string) (app.SchemeRoute, error) { return route, nil }
	options.ClaimSchemeHandler = func(string) error { return nil }
	options.ReleaseSchemeHandler = func(string, string) error { return nil }
	options.SchemeSettings = func() bool { return true }
	var openedScheme string
	options.OpenSchemeSettings = func(scheme string) error {
		openedScheme = scheme
		return nil
	}

	state := newTestState(t, options)
	driver := paneDriver(t, state, gfx.Size{Width: 1200, Height: 1000})
	clickPaintedHit(t, driver, hitWindowSettings)
	clickPaintedHit(t, driver, hitSettingsCategoryList.At(int(settingsGeneral)))
	clickPaintedHit(t, driver, hitSettingsJMSHandlerToggle)

	if state.jmsHandlerThisApp {
		t.Fatal("switch turned on while OS route remained on another app")
	}
	if state.jmsHandlerPrevious != "" {
		t.Fatalf("blocked claim corrupted saved previous handler: %q", state.jmsHandlerPrevious)
	}
	if len(state.fileNotices.items) != 1 || state.fileNotices.items[0].kind != components.ToastWarning ||
		!strings.Contains(state.fileNotices.items[0].detail, "Netcatty.exe") {
		t.Fatalf("blocked claim left no visible warning toast: %+v", state.fileNotices.items)
	}
	_, texts := paintedTexts(state)
	if !containsSubstring(texts, "Netcatty.exe") {
		t.Fatalf("blocked claim left no lasting inline explanation: %q", texts)
	}

	// Clicking the toggle repeatedly should replace, not stack, the notice.
	clickPaintedHit(t, driver, hitSettingsJMSHandlerToggle)
	if len(state.fileNotices.items) != 1 {
		t.Fatalf("repeated blocked clicks stacked %d notices, want 1", len(state.fileNotices.items))
	}

	clickPaintedHit(t, driver, hitSettingsJMSHandlerOpenSettings)
	if openedScheme != "jms" {
		t.Fatalf("OpenSystemSettings opened scheme %q, want %q", openedScheme, "jms")
	}

	// On Windows, registering our capability alongside another app causes
	// AssocQueryStringW to return OpenWith.exe until UserChoice picks a winner.
	// Surface the generic blocked guidance without naming OpenWith.exe, and a
	// repeated blocked toggle click must never replace the prior association
	// with OpenWith.exe.
	route = app.SchemeRoute{Handler: `C:\WINDOWS\system32\OpenWith.exe`}
	state.WindowActivated()
	_, texts = paintedTexts(state)
	if state.jmsHandlerFeedbackText() != state.messages.Tools.GeneralJMSHandlerBlocked ||
		containsSubstring(texts, "OpenWith.exe") ||
		!containsSubstring(texts, "did not switch jms:// links to Motty") {
		t.Fatalf("OpenWith.exe route feedback = %q / texts = %q, want generic blocked guidance without OpenWith.exe",
			state.jmsHandlerFeedbackText(), texts)
	}
	clickPaintedHit(t, driver, hitSettingsJMSHandlerToggle)
	if strings.Contains(strings.ToLower(state.jmsHandlerPendingPrevious), "openwith") {
		t.Fatalf("repeated blocked click recorded OpenWith.exe in pending previous: %q", state.jmsHandlerPendingPrevious)
	}
	if state.jmsHandlerPendingPrevious == "" {
		t.Fatal("repeated blocked click discarded preserved prior association")
	}

	// Simulate the user choosing Motty in OS Settings and switching back.
	route = app.SchemeRoute{Handler: `C:\Program Files\Motty\motty.exe`, ThisApp: true}
	state.WindowActivated()
	paintedTexts(state)
	if !state.jmsHandlerThisApp {
		t.Fatal("WindowActivated did not refresh jms:// takeover state")
	}
	if state.jmsHandlerFeedback.kind != jmsHandlerFeedbackNone {
		t.Fatalf("pending notice stayed after OS takeover: %+v", state.jmsHandlerFeedback)
	}
	wantPrevious := `viva-win-assoc:{"v":1,"handler":"D:\\Program Files\\Netcatty\\Netcatty.exe"}`
	if state.jmsHandlerPrevious != wantPrevious {
		t.Fatalf("previous handler after OS takeover = %q, want %q", state.jmsHandlerPrevious, wantPrevious)
	}

	// Now simulate release blocked by OS, then resolved in OS Settings.
	clickPaintedHit(t, driver, hitSettingsJMSHandlerToggle)
	if !state.jmsHandlerThisApp || state.jmsHandlerFeedback.kind != jmsHandlerFeedbackReleaseBlocked {
		t.Fatalf("blocked release state: thisApp=%v feedback=%+v", state.jmsHandlerThisApp, state.jmsHandlerFeedback)
	}
	route = app.SchemeRoute{Handler: `D:\Program Files\Netcatty\Netcatty.exe`, ThisApp: false}
	state.WindowActivated()
	paintedTexts(state)
	if state.jmsHandlerThisApp || state.jmsHandlerFeedback.kind != jmsHandlerFeedbackNone || state.jmsHandlerPrevious != "" {
		t.Fatalf("WindowActivated did not clear release notice: thisApp=%v feedback=%+v prev=%q",
			state.jmsHandlerThisApp, state.jmsHandlerFeedback, state.jmsHandlerPrevious)
	}
}

func TestJMSHandlerInitialOpenWithDoesNotRecordPendingPrevious(t *testing.T) {
	_, options := newWorld(t)
	options.DefaultSchemeRoute = func(string) (app.SchemeRoute, error) {
		return app.SchemeRoute{Handler: `C:\Windows\System32\OpenWith.exe`}, nil
	}
	options.ClaimSchemeHandler = func(string) error { return nil }
	options.SchemeSettings = func() bool { return true }
	options.OpenSchemeSettings = func(string) error { return nil }

	state := newTestState(t, options)
	openGeneralSettings(state)
	state.Click(hitSettingsJMSHandlerToggle)
	if state.jmsHandlerPendingPrevious != "" {
		t.Fatalf("blocked claim recorded OpenWith.exe as pending previous: %q", state.jmsHandlerPendingPrevious)
	}
}

func TestJMSHandlerBlockedNoticeToastActionOpensSettings(t *testing.T) {
	_, options := newWorld(t)
	options.DefaultSchemeRoute = func(string) (app.SchemeRoute, error) {
		return app.SchemeRoute{Handler: `D:\Program Files\Netcatty\Netcatty.exe`}, nil
	}
	options.ClaimSchemeHandler = func(string) error { return nil }
	options.SchemeSettings = func() bool { return true }
	var openedScheme string
	options.OpenSchemeSettings = func(scheme string) error {
		openedScheme = scheme
		return nil
	}

	state := newTestState(t, options)
	driver := paneDriver(t, state, gfx.Size{Width: 1200, Height: 1000})
	clickPaintedHit(t, driver, hitWindowSettings)
	clickPaintedHit(t, driver, hitSettingsCategoryList.At(int(settingsGeneral)))
	clickPaintedHit(t, driver, hitSettingsJMSHandlerToggle)

	if len(state.fileNotices.items) != 1 || state.fileNotices.items[0].action.IsZero() {
		t.Fatalf("expected action toast on blocked takeover, got %+v", state.fileNotices.items)
	}
	clickPaintedHit(t, driver, state.fileNotices.items[0].action)
	if openedScheme != "jms" {
		t.Fatalf("toast action opened scheme %q, want %q", openedScheme, "jms")
	}
}

// Where the platform cannot report who handles jms://, no switch is shown at all,
// so the user is never offered a control that would lie.
func TestJMSHandlerSettingHiddenWhenThePlatformCannotTell(t *testing.T) {
	_, options := newWorld(t)
	options.DefaultSchemeRoute = func(string) (app.SchemeRoute, error) { return app.SchemeRoute{}, app.ErrUnsupported }

	state := newTestState(t, options)
	openGeneralSettings(state)
	_, texts := paintedTexts(state)
	if contains(texts, state.messages.Tools.GeneralJMSHandler) {
		t.Fatalf("a switch was shown on a platform that cannot report the handler: %q", texts)
	}
}

// The settings search offers the switch only where General draws it: a result
// for a row the page hides would scroll to nothing.
func TestJMSHandlerSearchFollowsTheSwitch(t *testing.T) {
	for _, supported := range []bool{true, false} {
		_, options := newWorld(t)
		options.DefaultSchemeRoute = func(string) (app.SchemeRoute, error) {
			if !supported {
				return app.SchemeRoute{}, app.ErrUnsupported
			}
			return app.SchemeRoute{ThisApp: true}, nil
		}
		state := newTestState(t, options)
		searchSettings(t, state, "jumpserver")
		found := false
		for _, result := range state.settings.results[:state.settings.count] {
			found = found || result.label == state.messages.Tools.GeneralJMSHandler
		}
		if found != supported {
			t.Errorf("platform reports the handler=%v: the search offers the switch=%v", supported, found)
		}
	}
}

func TestJMSHandlerFeedbackRowSurvivesNarrowLayout(t *testing.T) {
	_, options := newWorld(t)
	options.DefaultSchemeRoute = func(string) (app.SchemeRoute, error) {
		return app.SchemeRoute{Handler: `D:\Program Files\Netcatty\Netcatty.exe`}, nil
	}
	options.ClaimSchemeHandler = func(string) error { return nil }
	options.SchemeSettings = func() bool { return true }
	options.OpenSchemeSettings = func(string) error { return nil }

	state := newTestState(t, options)
	openGeneralSettings(state)
	state.Click(hitSettingsJMSHandlerToggle)

	for _, width := range []float32{640, MinimumWindowWidth} {
		// Use a tall canvas so scrolling does not clip lower General rows while
		// still testing narrow card wrapping and stacking at each width.
		canvas, _ := paintAt(state, gfx.Size{Width: width, Height: 2400})
		toggleHit, ok := hitByID(canvas, hitSettingsJMSHandlerToggle)
		if !ok {
			t.Fatalf("toggle switch missing at width %v", width)
		}
		if toggleHit.Bounds.Width <= 0 || toggleHit.Bounds.X < 0 || toggleHit.Bounds.X+toggleHit.Bounds.Width > width {
			t.Fatalf("toggle switch bounds %+v exceed width %v", toggleHit.Bounds, width)
		}
		if state.canOpenJMSHandlerSystemSettings() {
			btnHit, ok := hitByID(canvas, hitSettingsJMSHandlerOpenSettings)
			if !ok {
				t.Fatalf("Open System Settings button missing at width %v (toggle bounds %+v)", width, toggleHit.Bounds)
			}
			if btnHit.Bounds.Width <= 0 || btnHit.Bounds.Height <= 0 || btnHit.Bounds.X < 0 || btnHit.Bounds.X+btnHit.Bounds.Width > width {
				t.Fatalf("Open System Settings button bounds %+v exceed width %v", btnHit.Bounds, width)
			}
		}
	}
}

func openGeneralSettings(state *State) {
	state.activeSection = sectionSettings
	state.settingsCategory = settingsGeneral
}

func searchSettings(t *testing.T, state *State, query string) *gfx.Canvas {
	t.Helper()
	state.Click(hitSettings)
	typeInto(state, hitSettingsSearch, query)
	canvas, _ := paintedTexts(state)
	return canvas
}
