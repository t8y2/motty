package workbench

import (
	"fmt"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"motty/internal/desktop"
	"motty/internal/i18n"
)

// A depth of zero retains the 32-bit default on disk. Only RDP has two
// transports at that depth. VNC's independent encoding select stays unchanged.
type colorDepthChoice struct {
	depth  int
	bitmap bool
}

var (
	vncColorDepths = [...]colorDepthChoice{{}, {depth: 16}, {depth: 8}}
	rdpColorDepths = [...]colorDepthChoice{{}, {bitmap: true}, {depth: 24}, {depth: 16}}
	vncEncodings   = [...]desktop.Encoding{desktop.EncodingAuto, desktop.EncodingZRLE, desktop.EncodingHextile, desktop.EncodingRaw}
)

func vncColorDepth(depth int) int {
	if depth == 16 || depth == 8 {
		return depth
	}
	return 0
}

// A 16/24-bit RDP session already uses bitmap updates. Do not carry its
// implicit transport over to a later selection of the default depth.
func rdpColorDepth(depth int, encoding desktop.Encoding) (int, desktop.Encoding) {
	switch depth {
	case 16, 24:
		return depth, desktop.EncodingAuto
	case 0, 32:
		if encoding == desktop.EncodingBitmap {
			return 0, desktop.EncodingBitmap
		}
	}
	return 0, desktop.EncodingAuto
}

func (e *hostEditor) rdpGraphicsEnabled() bool {
	depth, encoding := rdpColorDepth(e.colorDepth, e.desktopEncoding)
	return depth == 0 && encoding == desktop.EncodingAuto
}

func colorDepthSelection(rdp bool, depth int, encoding desktop.Encoding) ([]colorDepthChoice, colorDepthChoice) {
	if rdp {
		depth, encoding = rdpColorDepth(depth, encoding)
		return rdpColorDepths[:], colorDepthChoice{depth: depth, bitmap: encoding == desktop.EncodingBitmap}
	}
	return vncColorDepths[:], colorDepthChoice{depth: vncColorDepth(depth)}
}

func (choice colorDepthChoice) apply(rdp bool, depth *int, encoding *desktop.Encoding) {
	*depth = choice.depth
	if rdp {
		*encoding = desktop.EncodingAuto
		if choice.bitmap {
			*encoding = desktop.EncodingBitmap
		}
	}
}

func (state *State) colorDepthLabel(choice colorDepthChoice) string {
	m := state.messages.Desktop
	if choice.bitmap {
		return fmt.Sprintf(m.ColorDepthBitmapFmt, 32)
	}
	if choice.depth == 0 {
		return fmt.Sprintf(m.ColorDepthDefaultFmt, 32)
	}
	return fmt.Sprintf(m.ColorDepthFmt, choice.depth)
}

func (state *State) desktopEncodingLabel(encoding desktop.Encoding) string {
	m := state.messages.Desktop
	switch encoding {
	case desktop.EncodingZRLE:
		return m.EncodingZRLE
	case desktop.EncodingHextile:
		return m.EncodingHextile
	case desktop.EncodingRaw:
		return m.EncodingRaw
	}
	return m.EncodingAuto
}

// desktopQualityRowsHeight is the room of the quality section for a protocol: a
// heading, then one row of selects (VNC: the depth and the encoding side by
// side; RDP: the depth and the resolution, then the remote scale beside a custom
// resolution's field) and for RDP the effect switches in two columns.
func desktopQualityRowsHeight(protocol hostProtocol) float32 {
	height := float32(groupHeadingHeight + qualityHeadingGap + hostFormRowHeight + 16)
	if protocol == protocolRDP {
		// The remote scale row, which holds a custom resolution's field too.
		height += hostFormRowHeight + effectRows*(12+dialogCheckHeight)
	}
	return height
}

const (
	// qualityHeadingGap separates the heading from the field label under it.
	qualityHeadingGap = 8
	// effectRows is the rows of the two columns the effect switches stand in.
	effectRows = (rdpEffectCount + 1) / 2
)

// rdpEffectCount is how many effect switches the RDP section has.
const rdpEffectCount = 7

// hostQualityBody is where the quality section's selects were laid out.
type hostQualityBody struct {
	depthField, encodingField ui.FormFieldState
	depthBox, encodingBox     ui.Box
	depthChoice               colorDepthChoice
	encodingChoice            desktop.Encoding
}

// effectChoice is one RDP effect: its switch, its words and the setting it
// flips.
type effectChoice struct {
	id      gfx.ID
	label   string
	setting *bool
}

// effectChoices are the RDP effects in the order they are listed, over the
// settings of effects.
func effectChoices(m i18n.DesktopMessages, effects *desktop.Effects) [rdpEffectCount]effectChoice {
	return [rdpEffectCount]effectChoice{
		{hitDialogEffectWallpaper, m.EffectWallpaper, &effects.Wallpaper},
		{hitDialogEffectFontSmoothing, m.EffectFontSmoothing, &effects.FontSmoothing},
		{hitDialogEffectComposition, m.EffectComposition, &effects.Composition},
		{hitDialogEffectWindowDrag, m.EffectWindowDrag, &effects.WindowDrag},
		{hitDialogEffectAnimations, m.EffectAnimations, &effects.Animations},
		{hitDialogEffectThemes, m.EffectThemes, &effects.Themes},
		{hitDialogEffectCursorShadow, m.EffectCursorShadow, &effects.CursorShadow},
	}
}

// effectSwitches are the editor's effects.
func (state *State) effectSwitches() [rdpEffectCount]effectChoice {
	return effectChoices(state.messages.Desktop, &state.editor.effects)
}

// declareDesktopQualityRows lays out the quality section of a VNC or RDP host.
func (state *State) declareDesktopQualityRows() {
	editor, form, m := &state.editor, &state.editor.form, state.messages.Desktop
	b := &form.qualityBody
	*b = hostQualityBody{}
	form.resolutionBody = hostResolutionBody{}
	form.scaleBody = hostScaleBody{}
	rowHeight := float32(hostFormRowHeight)
	rdp := editor.form.layoutProtocol == protocolRDP
	depths, current := colorDepthSelection(rdp, editor.colorDepth, editor.desktopEncoding)
	customResolution := rdp && editor.resolution == customDesktopSize
	depthSelect := func() {
		b.depthChoice = current
		ui.FormField(&b.depthField, m.ColorDepthField).FillWidth().Height(rowHeight).Children(func() {
			b.depthBox = ui.Select(&b.depthChoice, depths, state.colorDepthLabel).Label(m.ColorDepthField)
			if b.depthBox.Changed() {
				b.depthChoice.apply(rdp, &editor.colorDepth, &editor.desktopEncoding)
				state.dialogError = ""
			}
		})
	}
	ui.Column().FillWidth().Children(func() {
		ui.Column().Height(groupHeadingHeight).Children(func() {
			ui.Column().Height(1).MarginSides(12, 0, 0, 0).Background(withAlpha(state.pal.line, 0.7))
			ui.Text(m.QualityHeading).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(state.pal.muted).MarginSides(8, 0, 0, 2)
		})
		ui.Slot().Height(qualityHeadingGap)
		if rdp {
			ui.Row().FillWidth().Height(rowHeight).Gap(8).Children(func() {
				ui.Column().Grow(1).Children(depthSelect)
				ui.Column().Grow(1).Children(func() { state.declareResolutionSelect(rowHeight) })
			})
			ui.Row().FillWidth().Height(rowHeight).Gap(8).Children(func() {
				ui.Column().Grow(1).Children(func() { state.declareScaleSelect(rowHeight) })
				ui.Column().Grow(1).Children(func() {
					if customResolution {
						state.declareResolutionCustom(rowHeight)
					}
				})
			})
			effects := state.effectSwitches()
			ui.Row().FillWidth().Height(effectRows * (12 + dialogCheckHeight)).Gap(8).Children(func() {
				for column := range 2 {
					ui.Column().Grow(1).Children(func() {
						for index := column * effectRows; index < min((column+1)*effectRows, len(effects)); index++ {
							state.declareDialogCheck(effects[index].id, effects[index].label, *effects[index].setting, 12, 0)
						}
					})
				}
			})
			ui.Slot().Height(16)
			return
		}
		ui.Row().FillWidth().Height(rowHeight).Gap(8).Children(func() {
			ui.Column().Grow(1).Children(depthSelect)
			ui.Column().Grow(1).Children(func() {
				if editor.desktopEncoding.ValidVNC() {
					b.encodingChoice = editor.desktopEncoding
				}
				ui.FormField(&b.encodingField, m.EncodingPreferenceField).FillWidth().Height(rowHeight).Children(func() {
					b.encodingBox = ui.Select(&b.encodingChoice, vncEncodings[:], state.desktopEncodingLabel).Label(m.EncodingPreferenceField)
					if b.encodingBox.Changed() {
						editor.desktopEncoding = b.encodingChoice
						state.dialogError = ""
					}
				})
			})
		})
		ui.Slot().Height(16)
	})
}

// clickDesktopQuality handles the effect switches of an RDP host.
func (state *State) clickDesktopQuality(id gfx.ID) bool {
	for _, effect := range state.effectSwitches() {
		if effect.id == id {
			*effect.setting = !*effect.setting
			return true
		}
	}
	return false
}
