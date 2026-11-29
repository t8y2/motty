package workbench

import (
	"fmt"
	"runtime"

	"github.com/vivaui/viva/ui"
)

// An RDP host's remote interface scale is the DesktopScaleFactor its server is
// asked for, in the handshake and in every resize after it. It is the remote
// session's DPI, not the scale this computer draws at, so following this
// display changes a shared Windows session's taskbar and fonts for everyone who
// signs in to it (#1465), while asking for 100% leaves the picture to be scaled
// up on a scaled display, which softens its text.
//
// A host that never chose gets the default of the platform's own client. On
// Windows the system's Remote Desktop Connection sends the display's scale, and
// 125% and 150% displays are common there, where scaling a 100% picture up by a
// fraction blurs it most. On macOS the platform's Remote Desktop client asks for
// 100% unless Retina optimization is turned on, and a Retina display scales the
// picture by a whole 2x.

// desktopScale is a remote interface scale choice. The zero value is the
// platform's default, so a host that never chose follows it wherever it opens.
type desktopScale uint8

const (
	desktopScaleDefault desktopScale = iota
	// desktopScaleStandard asks for 100%: the pane's logical size, scaled up to
	// it on a scaled display.
	desktopScaleStandard
	// desktopScaleDisplay asks for the pane's device pixels at the display's
	// scale, so the picture is drawn pixel for pixel.
	desktopScaleDisplay
)

// platformDesktopScale is what a host that never chose asks for here.
var platformDesktopScale = defaultDesktopScaleFor(runtime.GOOS)

func defaultDesktopScaleFor(goos string) desktopScale {
	if goos == "windows" {
		return desktopScaleDisplay
	}
	return desktopScaleStandard
}

// desktopScaleChoices are what the remote scale select lists.
var desktopScaleChoices = [...]desktopScale{desktopScaleStandard, desktopScaleDisplay}

// resolved is the choice that applies: the platform's default when none was made.
func (scale desktopScale) resolved() desktopScale {
	if scale == desktopScaleDefault {
		return platformDesktopScale
	}
	return scale
}

// stored is a choice made in a select as a host keeps it: picking this
// platform's default is no choice, so the record keeps following the default
// of whichever platform opens it.
func (scale desktopScale) stored() desktopScale {
	if scale == platformDesktopScale {
		return desktopScaleDefault
	}
	return scale
}

// saved is the choice as the catalog writes it: nothing for the default, so a
// record that never chose stays what it was.
func (scale desktopScale) saved() string {
	switch scale {
	case desktopScaleDisplay:
		return "display"
	case desktopScaleStandard:
		return "100"
	}
	return ""
}

// parseDesktopScale reads a saved choice; anything it does not know is the
// default.
func parseDesktopScale(saved string) desktopScale {
	switch saved {
	case "display":
		return desktopScaleDisplay
	case "100":
		return desktopScaleStandard
	}
	return desktopScaleDefault
}

// remoteScale is the interface scale a host's server is asked for on a display
// of pixelScale: the display's when the host follows it, and always 100% at a
// fixed resolution, which is a size, not a scale.
func (host Host) remoteScale(pixelScale float32) float32 {
	if _, fixed := host.fixedDesktopSize(); fixed || !host.followsDisplayScale() || pixelScale <= 0 {
		return 1
	}
	return pixelScale
}

// followsDisplayScale reports whether the host's choice, or the platform's
// default when it made none, is to follow this display.
func (host Host) followsDisplayScale() bool {
	return host.DesktopScale.resolved() == desktopScaleDisplay
}

// desktopScaleLabel names a choice, marking the one this platform defaults to.
func (state *State) desktopScaleLabel(scale desktopScale) string {
	m := state.messages.Desktop
	label := m.RemoteScaleStandard
	if scale == desktopScaleDisplay {
		label = m.RemoteScaleDisplay
	}
	if scale == platformDesktopScale {
		return fmt.Sprintf(m.RemoteScaleDefaultFmt, label)
	}
	return label
}

// hostScaleBody is where the remote scale select of the host form was laid out.
type hostScaleBody struct {
	field  ui.FormFieldState
	box    ui.Box
	choice desktopScale
}

// declareScaleSelect lays out the remote scale select of an RDP host, under the
// resolution. A fixed resolution is always at 100%, so the select shows that and
// cannot be changed while one is chosen.
func (state *State) declareScaleSelect(c ui.C, rowHeight float32) {
	editor, form, m := &state.editor, &state.editor.form, state.messages.Desktop
	b := &form.scaleBody
	fixed := editor.resolution != (desktopSize{})
	b.choice = editor.desktopScale.resolved()
	if fixed {
		b.choice = desktopScaleStandard
	}
	ui.FormField(c, &b.field, m.RemoteScaleField).FillWidth().Height(rowHeight).Children(func() {
		b.box = ui.Select(c, &b.choice, desktopScaleChoices[:], state.desktopScaleLabel).Label(m.RemoteScaleField).Disabled(fixed)
		if b.box.Changed() && !fixed {
			editor.desktopScale = b.choice.stored()
			state.dialogError = ""
		}
	})
}
