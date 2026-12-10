package workbench

import (
	"errors"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
)

// The jms:// row reflects the system's handler, and taking it over records the
// previous handler so a later release can put it back, surviving a restart.
func TestJMSHandlerSettingTakesOverAndRemembersPrevious(t *testing.T) {
	_, options := newWorld(t)
	route := app.SchemeRoute{Handler: "com.jumpserver.client"}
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
		route = app.SchemeRoute{Handler: previous}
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
	if claimed != 1 || !state.jmsHandlerThisApp || state.jmsHandlerPrevious != "com.jumpserver.client" {
		t.Fatalf("after claim: claimed %d, thisApp %v, previous %q", claimed, state.jmsHandlerThisApp, state.jmsHandlerPrevious)
	}
	state.Close()

	again := newTestState(t, options)
	openGeneralSettings(again)
	paintedTexts(again) // painting the General page reads the current handler
	if again.jmsHandlerPrevious != "com.jumpserver.client" || !again.jmsHandlerThisApp {
		t.Fatalf("after restart: previous %q, thisApp %v", again.jmsHandlerPrevious, again.jmsHandlerThisApp)
	}
	again.Click(hitSettingsJMSHandlerToggle)
	if released != 1 || releasedTo != "com.jumpserver.client" || again.jmsHandlerThisApp {
		t.Fatalf("after release: released %d to %q, thisApp %v", released, releasedTo, again.jmsHandlerThisApp)
	}
	again.Close()
}

// A failed release leaves the switch on and says why, rather than pretending the
// scheme went back.
func TestJMSHandlerSettingKeepsTheSwitchAfterAFailedRelease(t *testing.T) {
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
