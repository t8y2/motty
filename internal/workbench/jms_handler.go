package workbench

import (
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var (
	// hitSettingsJMSHandlerToggle is the "take over jms:// links" switch on the
	// General settings page.
	hitSettingsJMSHandlerToggle = tree.ID(settingsHits, "jms-handler")
	// hitSettingsJMSHandlerOpenSettings opens the OS default-apps page when the
	// platform requires manual confirmation to change the jms:// handler.
	hitSettingsJMSHandlerOpenSettings = tree.ID(settingsHits, "jms-handler-open-settings")
)

type jmsHandlerFeedbackKind uint8

const (
	jmsHandlerFeedbackNone jmsHandlerFeedbackKind = iota
	jmsHandlerFeedbackError
	jmsHandlerFeedbackClaimBlocked
	jmsHandlerFeedbackReleaseBlocked
)

// jmsHandlerIntent is which way the switch was asked to move when an error was
// reported, so a later refresh can tell whether the system now matches it.
type jmsHandlerIntent uint8

const (
	jmsHandlerIntentRoute    jmsHandlerIntent = iota // the route could not be read
	jmsHandlerIntentClaim                            // turning the switch on failed
	jmsHandlerIntentRelease                          // turning the switch off failed
	jmsHandlerIntentSettings                         // the system settings did not open
)

type jmsHandlerFeedback struct {
	kind   jmsHandlerFeedbackKind
	intent jmsHandlerIntent
	err    error
	target string
}

// WindowActivated refreshes system-owned settings that may have changed while
// the window was in the background, such as the jms:// link handler.
func (state *State) WindowActivated() {
	state.jmsHandlerQueried = false
}

// refreshJMSHandler reads which application the system routes jms:// to, so the
// General setting shows the current handler and its switch matches it. It reads
// the system's own registration and changes nothing.
func (state *State) refreshJMSHandler() {
	state.jmsHandlerQueried = true
	state.jmsHandlerFailed = false
	state.jmsHandlerRouteErr = nil
	if state.options.DefaultSchemeRoute == nil {
		state.jmsHandlerFailed = true
		return
	}
	route, err := state.options.DefaultSchemeRoute("jms")
	if err != nil {
		state.jmsHandlerFailed = true
		state.jmsHandlerRouteErr = err
		return
	}
	state.jmsHandlerThisApp = route.ThisApp
	state.jmsHandlerTarget = route.Handler
	state.jmsHandlerAssociation = jmsHandlerRouteAssociation(route)
	state.reconcileJMSHandlerFeedback()
}

// reconcileJMSHandlerFeedback clears any pending system-settings prompt once a
// background refresh observes that the system handler moved to the wanted side.
//
// The association recorded before an unfinished claim (jmsHandlerPendingPrevious)
// is saved, so it is promoted to jmsHandlerPrevious whenever the system is seen
// routing jms:// to Motty, even after a restart that dropped the feedback.
func (state *State) reconcileJMSHandlerFeedback() {
	changed := false
	if state.jmsHandlerPendingPrevious != "" {
		switch {
		case state.jmsHandlerThisApp:
			state.jmsHandlerPrevious = state.jmsHandlerPendingPrevious
			state.clearJMSHandlerPending()
			changed = true
		case jmsHandlerDisplayName(state.jmsHandlerTarget) != "" &&
			!strings.EqualFold(state.jmsHandlerTarget, state.jmsHandlerPendingHandler):
			// The user chose some other application in the system settings, so the
			// association recorded before the blocked claim no longer describes the
			// system. A chooser stub or no handler keeps it.
			state.clearJMSHandlerPending()
			changed = true
		}
	}
	feedback := state.jmsHandlerFeedback
	resolved := false
	switch feedback.kind {
	case jmsHandlerFeedbackClaimBlocked:
		if state.jmsHandlerThisApp {
			resolved = true
		} else {
			state.jmsHandlerFeedback.target = state.jmsHandlerTarget
		}
	case jmsHandlerFeedbackReleaseBlocked:
		resolved = !state.jmsHandlerThisApp
	case jmsHandlerFeedbackError:
		switch feedback.intent {
		case jmsHandlerIntentClaim:
			resolved = state.jmsHandlerThisApp
		case jmsHandlerIntentRelease:
			resolved = !state.jmsHandlerThisApp
		case jmsHandlerIntentRoute:
			// The error was that the route could not be read; this refresh read it.
			resolved = true
		}
		// A failure to open the system settings stays until the user retries.
	}
	if resolved {
		releaseWanted := feedback.kind == jmsHandlerFeedbackReleaseBlocked ||
			(feedback.kind == jmsHandlerFeedbackError && feedback.intent == jmsHandlerIntentRelease)
		if releaseWanted && state.jmsHandlerPrevious != "" {
			// The user moved jms:// to another application themselves, so there is
			// nothing left for Motty to hand back.
			state.jmsHandlerPrevious = ""
			changed = true
		}
		state.jmsHandlerFeedback = jmsHandlerFeedback{}
		state.dismissJMSHandlerNotices()
	}
	if changed {
		state.save()
	}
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

// jmsHandlerRouteAssociation returns the platform association token to record
// for release, falling back to Handler when the platform does not supply one
// while refusing chooser intermediaries like OpenWith.exe.
func jmsHandlerRouteAssociation(route app.SchemeRoute) string {
	if route.Association != "" {
		return route.Association
	}
	if jmsHandlerDisplayName(route.Handler) == "" {
		return ""
	}
	return route.Handler
}

// jmsHandlerDisplayName formats a platform handler identifier (an executable
// path on Windows, a desktop entry on Linux, or an app name/bundle on macOS)
// for a user-facing notice.
func jmsHandlerDisplayName(target string) string {
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}
	if strings.ContainsAny(target, `/\`) {
		slash := strings.ReplaceAll(target, `\`, `/`)
		base := path.Base(slash)
		if base != "" && base != "." && base != "/" {
			target = base
		}
	}
	target = strings.TrimSuffix(target, ".desktop")
	// Windows AssocQueryStringW returns OpenWith.exe once multiple apps declare the
	// scheme without a UserChoice selection; treat it as unnamed rather than
	// blaming Windows' own chooser dialog.
	if strings.EqualFold(target, "OpenWith.exe") {
		return ""
	}
	return target
}

func (state *State) jmsHandlerFeedbackText() string {
	m := state.messages.Tools
	switch state.jmsHandlerFeedback.kind {
	case jmsHandlerFeedbackError:
		if state.jmsHandlerFeedback.err != nil {
			return fmt.Sprintf(m.GeneralJMSHandlerErrorFmt, state.jmsHandlerFeedback.err)
		}
	case jmsHandlerFeedbackClaimBlocked:
		if name := jmsHandlerDisplayName(state.jmsHandlerFeedback.target); name != "" {
			return fmt.Sprintf(m.GeneralJMSHandlerBlockedByFmt, name)
		}
		return m.GeneralJMSHandlerBlocked
	case jmsHandlerFeedbackReleaseBlocked:
		return m.GeneralJMSHandlerReleaseBlocked
	}
	return ""
}

func (state *State) canOpenJMSHandlerSystemSettings() bool {
	return state.options.SchemeSettings != nil && state.options.SchemeSettings() && state.options.OpenSchemeSettings != nil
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
	if detail := state.jmsHandlerFeedbackText(); detail != "" {
		if state.jmsHandlerFeedback.kind != jmsHandlerFeedbackError && state.canOpenJMSHandlerSystemSettings() {
			page.actionRow(m.GeneralJMSHandlerSystemTitle, detail, false,
				components.ButtonAction{ID: hitSettingsJMSHandlerOpenSettings, Label: m.GeneralJMSHandlerOpenSettings, Variant: components.ButtonDefault})
		} else {
			page.growRow().PadX(18).Children(func() {
				ui.Paragraph(detail, 0).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(state.pal.danger).LineHeight(17).Grow(1)
			})
		}
	}
}

func (state *State) dismissJMSHandlerNotices() {
	title := state.messages.Tools.GeneralJMSHandler
	for index := len(state.fileNotices.items) - 1; index >= 0; index-- {
		if state.fileNotices.items[index].title == title {
			id := state.fileNotices.items[index].id
			state.fileNotices.queue.Remove(id)
			state.fileNotices.removeItem(id)
		}
	}
}

func (state *State) reportJMSHandlerError(err error, intent jmsHandlerIntent) {
	if err == nil {
		err = errors.New("scheme handler unavailable")
	}
	m := state.messages.Tools
	state.jmsHandlerFeedback = jmsHandlerFeedback{kind: jmsHandlerFeedbackError, intent: intent, err: err}
	detail := state.jmsHandlerFeedbackText()
	state.dismissJMSHandlerNotices()
	state.showActionFailure(m.GeneralJMSHandler, err, detail)
}

func (state *State) reportJMSHandlerBlocked(kind jmsHandlerFeedbackKind, target string) {
	m := state.messages.Tools
	state.jmsHandlerFeedback = jmsHandlerFeedback{kind: kind, target: target}
	detail := state.jmsHandlerFeedbackText()
	state.dismissJMSHandlerNotices()
	if state.canOpenJMSHandlerSystemSettings() {
		state.status = detail
		state.fileNotices.showAction(fileNotice{
			title:       m.GeneralJMSHandler,
			detail:      detail,
			kind:        components.ToastWarning,
			actionLabel: m.GeneralJMSHandlerOpenSettings,
			onAction:    state.openJMSHandlerSystemSettings,
		})
		if state.options.Invalidate != nil {
			state.options.Invalidate()
		}
		return
	}
	state.showActionWarning(m.GeneralJMSHandler, detail)
}

func (state *State) openJMSHandlerSystemSettings() {
	if !state.canOpenJMSHandlerSystemSettings() {
		return
	}
	// The button is offered by a blocked claim or release; keep that direction so
	// the error clears once the user changes the handler another way.
	intent := jmsHandlerIntentSettings
	switch state.jmsHandlerFeedback.kind {
	case jmsHandlerFeedbackClaimBlocked:
		intent = jmsHandlerIntentClaim
	case jmsHandlerFeedbackReleaseBlocked:
		intent = jmsHandlerIntentRelease
	}
	state.jmsHandlerQueried = false
	if err := state.options.OpenSchemeSettings("jms"); err != nil {
		state.reportJMSHandlerError(err, intent)
	}
}

// clearJMSHandlerPending forgets the association recorded before a claim the
// system did not finish.
func (state *State) clearJMSHandlerPending() {
	state.jmsHandlerPendingPrevious = ""
	state.jmsHandlerPendingHandler = ""
}

// recordJMSHandlerPending saves the association jms:// had before a claim the
// system did not finish. An empty association has nothing to hand back.
func (state *State) recordJMSHandlerPending(association, handler string) {
	if association == "" {
		return
	}
	if state.jmsHandlerPendingPrevious == association && state.jmsHandlerPendingHandler == handler {
		return
	}
	state.jmsHandlerPendingPrevious = association
	state.jmsHandlerPendingHandler = handler
	state.save()
}

// toggleJMSHandler claims jms:// for Motty, or releases it back to the handler it
// had before, matching what the switch now shows. It reports whether state was
// saved.
func (state *State) toggleJMSHandler() bool {
	if !state.jmsHandlerQueried {
		state.refreshJMSHandler()
	}
	if state.jmsHandlerFailed {
		state.reportJMSHandlerError(state.jmsHandlerRouteErr, jmsHandlerIntentRoute)
		return false
	}
	wantTakeover := !state.jmsHandlerThisApp
	if wantTakeover {
		previous, previousHandler := state.jmsHandlerAssociation, state.jmsHandlerTarget
		if state.jmsHandlerPendingPrevious != "" {
			// A claim the system blocked earlier, possibly before a restart, already
			// recorded the association from before Motty touched it. Keep it rather
			// than the chooser or partly registered state seen now.
			previous, previousHandler = state.jmsHandlerPendingPrevious, state.jmsHandlerPendingHandler
		}
		if state.options.ClaimSchemeHandler != nil {
			if err := state.options.ClaimSchemeHandler("jms"); err != nil {
				// The user may still choose Motty in the system settings; keep what
				// to hand jms:// back to, as for a blocked claim.
				state.recordJMSHandlerPending(previous, previousHandler)
				state.reportJMSHandlerError(err, jmsHandlerIntentClaim)
				return false
			}
		}
		state.jmsHandlerQueried = false
		state.refreshJMSHandler()
		if state.jmsHandlerFailed {
			// The claim succeeded even though verifying it failed; keep what to
			// hand jms:// back to across reactivation or restart.
			state.recordJMSHandlerPending(previous, previousHandler)
			state.reportJMSHandlerError(state.jmsHandlerRouteErr, jmsHandlerIntentRoute)
			return false
		}
		if !state.jmsHandlerThisApp {
			// Save it now: the user may restart Motty before choosing it in the
			// system settings, and turning the switch off later still needs it.
			state.recordJMSHandlerPending(previous, previousHandler)
			state.reportJMSHandlerBlocked(jmsHandlerFeedbackClaimBlocked, state.jmsHandlerTarget)
			return false
		}
		state.jmsHandlerPrevious = previous
		state.clearJMSHandlerPending()
	} else {
		if state.options.ReleaseSchemeHandler != nil {
			if err := state.options.ReleaseSchemeHandler("jms", state.jmsHandlerPrevious); err != nil {
				state.reportJMSHandlerError(err, jmsHandlerIntentRelease)
				return false
			}
		}
		state.jmsHandlerQueried = false
		state.refreshJMSHandler()
		if state.jmsHandlerFailed {
			state.reportJMSHandlerError(state.jmsHandlerRouteErr, jmsHandlerIntentRoute)
			return false
		}
		if state.jmsHandlerThisApp {
			state.reportJMSHandlerBlocked(jmsHandlerFeedbackReleaseBlocked, state.jmsHandlerTarget)
			return false
		}
		state.jmsHandlerPrevious = ""
		state.clearJMSHandlerPending()
	}
	state.jmsHandlerFeedback = jmsHandlerFeedback{}
	state.dismissJMSHandlerNotices()
	saved := state.saveResult()
	state.jmsHandlerQueried = false
	state.refreshJMSHandler()
	return saved
}
