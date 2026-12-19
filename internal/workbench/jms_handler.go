package workbench

import "fmt"

// hitSettingsJMSHandlerToggle is the "take over jms:// links" switch on the
// General settings page.
var hitSettingsJMSHandlerToggle = tree.ID(settingsHits, "jms-handler")

// refreshJMSHandler reads which application the system routes jms:// to, so the
// General setting shows the current handler and its switch matches it. It reads
// the system's own registration and changes nothing.
func (state *State) refreshJMSHandler() {
	state.jmsHandlerQueried = true
	state.jmsHandlerFailed = false
	if state.options.DefaultSchemeRoute == nil {
		state.jmsHandlerFailed = true
		return
	}
	route, err := state.options.DefaultSchemeRoute("jms")
	if err != nil {
		state.jmsHandlerFailed = true
		return
	}
	state.jmsHandlerThisApp = route.ThisApp
	state.jmsHandlerTarget = route.Handler
}

// jmsHandlerDescription says who handles jms:// now, under the switch.
func (state *State) jmsHandlerDescription() string {
	m := state.messages.Tools
	switch {
	case state.jmsHandlerFailed:
		return m.GeneralJMSHandlerUnknown
	case state.jmsHandlerThisApp:
		return m.GeneralJMSHandlerThisApp
	case state.jmsHandlerTarget != "":
		return m.GeneralJMSHandlerOther
	default:
		return m.GeneralJMSHandlerNone
	}
}

// jmsHandlerOffered reports whether General shows the jms:// switch, so the
// settings search offers it only where the page draws it. A platform that cannot
// say who handles the scheme gets no switch: it would mislead.
func (state *State) jmsHandlerOffered() bool {
	if state.options.DefaultSchemeRoute == nil {
		return false
	}
	if !state.jmsHandlerQueried {
		state.refreshJMSHandler()
	}
	return !state.jmsHandlerFailed
}

// paintJMSHandlerSetting is the jms:// handler row, among the General rows about
// how the application takes part in the system.
func (state *State) paintJMSHandlerSetting(page *settingsPage) {
	if !state.jmsHandlerOffered() {
		return
	}
	m := state.messages.Tools
	page.editing("jms_handler_previous")
	page.toggleRow(m.GeneralJMSHandler, state.jmsHandlerDescription(), state.jmsHandlerThisApp, hitSettingsJMSHandlerToggle)
}

// toggleJMSHandler claims jms:// for Motty, or releases it back to the handler it
// had before, matching what the switch now shows. It reports whether a repaint is
// needed.
func (state *State) toggleJMSHandler() bool {
	if !state.jmsHandlerQueried {
		state.refreshJMSHandler()
	}
	if state.jmsHandlerFailed {
		return false
	}
	m := state.messages.Tools
	if state.jmsHandlerThisApp {
		if state.options.ReleaseSchemeHandler != nil {
			if err := state.options.ReleaseSchemeHandler("jms", state.jmsHandlerPrevious); err != nil {
				state.status = fmt.Sprintf(m.GeneralJMSHandlerErrorFmt, err)
				return false
			}
		}
		state.jmsHandlerPrevious = ""
	} else {
		previous := state.jmsHandlerTarget
		if state.options.ClaimSchemeHandler != nil {
			if err := state.options.ClaimSchemeHandler("jms"); err != nil {
				state.status = fmt.Sprintf(m.GeneralJMSHandlerErrorFmt, err)
				return false
			}
		}
		state.jmsHandlerPrevious = previous
	}
	state.save()
	state.jmsHandlerQueried = false
	state.refreshJMSHandler()
	return true
}
