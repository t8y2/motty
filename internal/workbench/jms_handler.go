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

type jmsHandlerFeedback struct {
	kind   jmsHandlerFeedbackKind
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
func (state *State) reconcileJMSHandlerFeedback() {
	switch state.jmsHandlerFeedback.kind {
	case jmsHandlerFeedbackClaimBlocked:
		if state.jmsHandlerThisApp {
			state.jmsHandlerFeedback = jmsHandlerFeedback{}
			state.jmsHandlerPrevious = state.jmsHandlerPendingPrevious
			state.jmsHandlerPendingPrevious = ""
			state.save()
		} else {
			state.jmsHandlerFeedback.target = state.jmsHandlerTarget
		}
	case jmsHandlerFeedbackReleaseBlocked:
		if !state.jmsHandlerThisApp {
			state.jmsHandlerFeedback = jmsHandlerFeedback{}
			state.jmsHandlerPrevious = ""
			state.jmsHandlerPendingPrevious = ""
			state.save()
		}
	case jmsHandlerFeedbackError:
		// Keep an error visible until the user retries or resets General settings.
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
	page.toggleRow(m.GeneralJMSHandler, state.jmsHandlerDescription(), state.jmsHandlerThisApp, hitSettingsJMSHandlerToggle)
	if detail := state.jmsHandlerFeedbackText(); detail != "" {
		if state.jmsHandlerFeedback.kind != jmsHandlerFeedbackError && state.canOpenJMSHandlerSystemSettings() {
			page.actionRowWrap(m.GeneralJMSHandlerSystemTitle, detail, false,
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

func (state *State) reportJMSHandlerError(err error) {
	if err == nil {
		err = errors.New("scheme handler unavailable")
	}
	m := state.messages.Tools
	state.jmsHandlerFeedback = jmsHandlerFeedback{kind: jmsHandlerFeedbackError, err: err}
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
	state.jmsHandlerQueried = false
	if err := state.options.OpenSchemeSettings("jms"); err != nil {
		state.reportJMSHandlerError(err)
	}
}

// toggleJMSHandler claims jms:// for Motty, or releases it back to the handler it
// had before, matching what the switch now shows. It reports whether state was
// saved.
func (state *State) toggleJMSHandler() bool {
	if !state.jmsHandlerQueried {
		state.refreshJMSHandler()
	}
	if state.jmsHandlerFailed {
		state.reportJMSHandlerError(state.jmsHandlerRouteErr)
		return false
	}
	wantTakeover := !state.jmsHandlerThisApp
	if wantTakeover {
		previous := state.jmsHandlerAssociation
		if state.jmsHandlerFeedback.kind == jmsHandlerFeedbackClaimBlocked && state.jmsHandlerPendingPrevious != "" {
			// Repeated blocked attempts must keep the pre-attempt association rather
			// than overwriting it with a chooser or intermediate state.
			previous = state.jmsHandlerPendingPrevious
		}
		if state.options.ClaimSchemeHandler != nil {
			if err := state.options.ClaimSchemeHandler("jms"); err != nil {
				state.reportJMSHandlerError(err)
				return false
			}
		}
		state.jmsHandlerQueried = false
		state.refreshJMSHandler()
		if state.jmsHandlerFailed {
			state.reportJMSHandlerError(state.jmsHandlerRouteErr)
			return false
		}
		if !state.jmsHandlerThisApp {
			state.jmsHandlerPendingPrevious = previous
			state.reportJMSHandlerBlocked(jmsHandlerFeedbackClaimBlocked, state.jmsHandlerTarget)
			return false
		}
		state.jmsHandlerPrevious = previous
		state.jmsHandlerPendingPrevious = ""
	} else {
		if state.options.ReleaseSchemeHandler != nil {
			if err := state.options.ReleaseSchemeHandler("jms", state.jmsHandlerPrevious); err != nil {
				state.reportJMSHandlerError(err)
				return false
			}
		}
		state.jmsHandlerQueried = false
		state.refreshJMSHandler()
		if state.jmsHandlerFailed {
			state.reportJMSHandlerError(state.jmsHandlerRouteErr)
			return false
		}
		if state.jmsHandlerThisApp {
			state.reportJMSHandlerBlocked(jmsHandlerFeedbackReleaseBlocked, state.jmsHandlerTarget)
			return false
		}
		state.jmsHandlerPrevious = ""
		state.jmsHandlerPendingPrevious = ""
	}
	state.jmsHandlerFeedback = jmsHandlerFeedback{}
	state.dismissJMSHandlerNotices()
	state.save()
	return true
}
