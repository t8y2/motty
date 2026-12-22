package workbench

import (
	"fmt"
	"math"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

// A terminal color scheme is the terminal's own look: its background and text,
// the cursor and the sixteen named colors. It does not touch the window around
// the terminal. The dark and the light look of the window each keep a scheme of
// their own, so the terminal changes with the window; a light scheme can still
// be chosen for the dark look and the other way round. The first scheme,
// Default, is whatever the application palette already uses.

type colorScheme struct {
	id                       string
	name                     string
	background               [3]uint8
	foreground               [3]uint8
	cursor                   [3]uint8
	ansi                     [16][3]uint8
	selection, selectionText [3]uint8
	customSelection          bool
}

const defaultSchemeID = "default"

// colorSchemes are the choices after Default, in the order Settings shows them.
var colorSchemes = [...]colorScheme{
	{
		// Windows Terminal's default colors, which it ships as "Campbell".
		id: "windows-terminal", name: "Windows Terminal",
		background: [3]uint8{0x0c, 0x0c, 0x0c}, foreground: [3]uint8{0xcc, 0xcc, 0xcc}, cursor: [3]uint8{0xff, 0xff, 0xff},
		ansi: [16][3]uint8{
			{0x0c, 0x0c, 0x0c}, {0xc5, 0x0f, 0x1f}, {0x13, 0xa1, 0x0e}, {0xc1, 0x9c, 0x00},
			{0x00, 0x37, 0xda}, {0x88, 0x17, 0x98}, {0x3a, 0x96, 0xdd}, {0xcc, 0xcc, 0xcc},
			{0x76, 0x76, 0x76}, {0xe7, 0x48, 0x56}, {0x16, 0xc6, 0x0c}, {0xf9, 0xf1, 0xa5},
			{0x3b, 0x78, 0xff}, {0xb4, 0x00, 0x9e}, {0x61, 0xd6, 0xd6}, {0xf2, 0xf2, 0xf2},
		},
	},
	{
		id: "dracula", name: "Dracula",
		background: [3]uint8{0x28, 0x2a, 0x36}, foreground: [3]uint8{0xf8, 0xf8, 0xf2}, cursor: [3]uint8{0xf8, 0xf8, 0xf2},
		ansi: [16][3]uint8{
			{0x3b, 0x3d, 0x4d}, {0xff, 0x55, 0x55}, {0x50, 0xfa, 0x7b}, {0xf1, 0xfa, 0x8c},
			{0xbd, 0x93, 0xf9}, {0xff, 0x79, 0xc6}, {0x8b, 0xe9, 0xfd}, {0xf8, 0xf8, 0xf2},
			{0x62, 0x72, 0xa4}, {0xff, 0x6e, 0x6e}, {0x69, 0xff, 0x94}, {0xff, 0xff, 0xa5},
			{0xd6, 0xac, 0xff}, {0xff, 0x92, 0xdf}, {0xa4, 0xff, 0xff}, {0xff, 0xff, 0xff},
		},
	},
	{
		id: "nord", name: "Nord",
		background: [3]uint8{0x2e, 0x34, 0x40}, foreground: [3]uint8{0xd8, 0xde, 0xe9}, cursor: [3]uint8{0xd8, 0xde, 0xe9},
		ansi: [16][3]uint8{
			{0x3b, 0x42, 0x52}, {0xbf, 0x61, 0x6a}, {0xa3, 0xbe, 0x8c}, {0xeb, 0xcb, 0x8b},
			{0x81, 0xa1, 0xc1}, {0xb4, 0x8e, 0xad}, {0x88, 0xc0, 0xd0}, {0xe5, 0xe9, 0xf0},
			{0x4c, 0x56, 0x6a}, {0xd0, 0x7a, 0x82}, {0xb1, 0xcc, 0x9a}, {0xf0, 0xd8, 0xa0},
			{0x92, 0xb0, 0xce}, {0xc2, 0x9d, 0xbd}, {0x8f, 0xbc, 0xbb}, {0xec, 0xef, 0xf4},
		},
	},
	{
		id: "one-dark", name: "One Dark",
		background: [3]uint8{0x28, 0x2c, 0x34}, foreground: [3]uint8{0xab, 0xb2, 0xbf}, cursor: [3]uint8{0x52, 0x8b, 0xff},
		ansi: [16][3]uint8{
			{0x3f, 0x44, 0x51}, {0xe0, 0x6c, 0x75}, {0x98, 0xc3, 0x79}, {0xe5, 0xc0, 0x7b},
			{0x61, 0xaf, 0xef}, {0xc6, 0x78, 0xdd}, {0x56, 0xb6, 0xc2}, {0xab, 0xb2, 0xbf},
			{0x5c, 0x63, 0x70}, {0xf0, 0x7e, 0x87}, {0xa9, 0xd4, 0x8a}, {0xf0, 0xcf, 0x8d},
			{0x74, 0xbd, 0xf5}, {0xd6, 0x8a, 0xea}, {0x68, 0xc5, 0xd0}, {0xff, 0xff, 0xff},
		},
	},
	{
		id: "tokyo-night", name: "Tokyo Night",
		background: [3]uint8{0x1a, 0x1b, 0x26}, foreground: [3]uint8{0xc0, 0xca, 0xf5}, cursor: [3]uint8{0xc0, 0xca, 0xf5},
		ansi: [16][3]uint8{
			{0x32, 0x34, 0x4a}, {0xf7, 0x76, 0x8e}, {0x9e, 0xce, 0x6a}, {0xe0, 0xaf, 0x68},
			{0x7a, 0xa2, 0xf7}, {0xbb, 0x9a, 0xf7}, {0x7d, 0xcf, 0xff}, {0xa9, 0xb1, 0xd6},
			{0x41, 0x48, 0x68}, {0xff, 0x89, 0x9d}, {0xb0, 0xe0, 0x7c}, {0xf0, 0xbd, 0x7a},
			{0x8d, 0xb3, 0xff}, {0xca, 0xab, 0xff}, {0x8f, 0xdb, 0xff}, {0xc0, 0xca, 0xf5},
		},
	},
	{
		id: "gruvbox-dark", name: "Gruvbox Dark",
		background: [3]uint8{0x28, 0x28, 0x28}, foreground: [3]uint8{0xeb, 0xdb, 0xb2}, cursor: [3]uint8{0xeb, 0xdb, 0xb2},
		ansi: [16][3]uint8{
			{0x3c, 0x38, 0x36}, {0xcc, 0x24, 0x1d}, {0x98, 0x97, 0x1a}, {0xd7, 0x99, 0x21},
			{0x45, 0x85, 0x88}, {0xb1, 0x62, 0x86}, {0x68, 0x9d, 0x6a}, {0xa8, 0x99, 0x84},
			{0x92, 0x83, 0x74}, {0xfb, 0x49, 0x34}, {0xb8, 0xbb, 0x26}, {0xfa, 0xbd, 0x2f},
			{0x83, 0xa5, 0x98}, {0xd3, 0x86, 0x9b}, {0x8e, 0xc0, 0x7c}, {0xeb, 0xdb, 0xb2},
		},
	},
	{
		id: "monokai", name: "Monokai",
		background: [3]uint8{0x27, 0x28, 0x22}, foreground: [3]uint8{0xf8, 0xf8, 0xf2}, cursor: [3]uint8{0xf8, 0xf8, 0xf0},
		ansi: [16][3]uint8{
			{0x3e, 0x3d, 0x32}, {0xf9, 0x26, 0x72}, {0xa6, 0xe2, 0x2e}, {0xf4, 0xbf, 0x75},
			{0x66, 0xd9, 0xef}, {0xae, 0x81, 0xff}, {0xa1, 0xef, 0xe4}, {0xf8, 0xf8, 0xf2},
			{0x75, 0x71, 0x5e}, {0xff, 0x4d, 0x8d}, {0xb8, 0xee, 0x4f}, {0xff, 0xd0, 0x8c},
			{0x80, 0xe3, 0xf5}, {0xc0, 0x9d, 0xff}, {0xb8, 0xf6, 0xee}, {0xff, 0xff, 0xff},
		},
	},
	{
		id: "solarized-dark", name: "Solarized Dark",
		background: [3]uint8{0x00, 0x2b, 0x36}, foreground: [3]uint8{0x83, 0x94, 0x96}, cursor: [3]uint8{0x93, 0xa1, 0xa1},
		ansi: [16][3]uint8{
			{0x07, 0x36, 0x42}, {0xdc, 0x32, 0x2f}, {0x85, 0x99, 0x00}, {0xb5, 0x89, 0x00},
			{0x26, 0x8b, 0xd2}, {0xd3, 0x36, 0x82}, {0x2a, 0xa1, 0x98}, {0xee, 0xe8, 0xd5},
			{0x58, 0x6e, 0x75}, {0xec, 0x5f, 0x5c}, {0xa3, 0xb6, 0x00}, {0xd9, 0xa4, 0x00},
			{0x4a, 0xa3, 0xe8}, {0xe0, 0x50, 0x9a}, {0x3c, 0xc0, 0xb5}, {0xfd, 0xf6, 0xe3},
		},
	},
	{
		id: "solarized-light", name: "Solarized Light",
		background: [3]uint8{0xfd, 0xf6, 0xe3}, foreground: [3]uint8{0x65, 0x7b, 0x83}, cursor: [3]uint8{0x58, 0x6e, 0x75},
		ansi: [16][3]uint8{
			{0x07, 0x36, 0x42}, {0xdc, 0x32, 0x2f}, {0x85, 0x99, 0x00}, {0xb5, 0x89, 0x00},
			{0x26, 0x8b, 0xd2}, {0xd3, 0x36, 0x82}, {0x2a, 0xa1, 0x98}, {0xee, 0xe8, 0xd5},
			{0x58, 0x6e, 0x75}, {0xcb, 0x4b, 0x16}, {0x6b, 0x81, 0x00}, {0x9a, 0x73, 0x00},
			{0x1f, 0x77, 0xb8}, {0xb0, 0x2a, 0x6e}, {0x1f, 0x8a, 0x82}, {0x93, 0xa1, 0xa1},
		},
	},
	{
		id: "github-light", name: "GitHub Light",
		background: [3]uint8{0xff, 0xff, 0xff}, foreground: [3]uint8{0x24, 0x29, 0x2f}, cursor: [3]uint8{0x09, 0x69, 0xda},
		ansi: [16][3]uint8{
			{0x24, 0x29, 0x2f}, {0xcf, 0x22, 0x2e}, {0x11, 0x63, 0x29}, {0x4d, 0x2d, 0x00},
			{0x09, 0x69, 0xda}, {0x82, 0x50, 0xdf}, {0x1b, 0x7c, 0x83}, {0x6e, 0x77, 0x81},
			{0x57, 0x60, 0x6a}, {0xa4, 0x0e, 0x26}, {0x1a, 0x7f, 0x37}, {0x63, 0x3c, 0x01},
			{0x21, 0x8b, 0xff}, {0xa4, 0x75, 0xf9}, {0x31, 0x92, 0xaa}, {0x8c, 0x95, 0x9f},
		},
	},
	{
		id: "one-light", name: "One Light",
		background: [3]uint8{0xfa, 0xfa, 0xfa}, foreground: [3]uint8{0x38, 0x3a, 0x42}, cursor: [3]uint8{0x52, 0x6f, 0xff},
		ansi: [16][3]uint8{
			{0x38, 0x3a, 0x42}, {0xe4, 0x56, 0x49}, {0x50, 0xa1, 0x4f}, {0xc1, 0x84, 0x01},
			{0x40, 0x78, 0xf2}, {0xa6, 0x26, 0xa4}, {0x01, 0x84, 0xbc}, {0xa0, 0xa1, 0xa7},
			{0x69, 0x6c, 0x77}, {0xe4, 0x56, 0x49}, {0x50, 0xa1, 0x4f}, {0x98, 0x68, 0x01},
			{0x40, 0x78, 0xf2}, {0xa6, 0x26, 0xa4}, {0x01, 0x84, 0xbc}, {0x56, 0x58, 0x61},
		},
	},
}

// schemeCount is how many hand-written built-in choices Settings offers,
// Default included. The embedded community collection and the user's directory
// follow these in the card list.
const schemeCount = len(colorSchemes) + 1

// schemeByID finds a scheme among the built-ins, the embedded collection and
// the user's directory.
func (state *State) schemeByID(id string) (*colorScheme, bool) {
	for i := range state.managedSchemes {
		if state.managedSchemes[i].id == id {
			return &state.managedSchemes[i], true
		}
	}
	for index := range colorSchemes {
		if colorSchemes[index].id == id {
			return &colorSchemes[index], true
		}
	}
	if index, ok := communitySchemeIndex[id]; ok {
		return &communitySchemes[index], true
	}
	if index, ok := state.dirSchemeIndex[id]; ok {
		return &state.dirSchemes[index], true
	}
	return nil, false
}

// normalizeSchemeID keeps a saved choice that still exists and falls back to
// Default for one a later or earlier release does not know.
func (state *State) normalizeSchemeID(id string) string {
	if _, ok := state.schemeByID(id); ok {
		return id
	}
	return defaultSchemeID
}

// activeScheme is the chosen scheme for the current appearance.
func (state *State) activeScheme() string {
	return state.terminalSchemes[state.terminalSchemeAppearance()]
}

// migrateTerminalScheme places the single scheme an earlier release saved. It
// sat in the terminal whatever the window looked like, so it goes to the look
// its own background suits and the other look keeps Default: nothing changes
// on screen until the user switches.
func (state *State) migrateTerminalScheme(id string) (dark, light string) {
	dark, light = defaultSchemeID, defaultSchemeID
	scheme, ok := state.schemeByID(id)
	switch {
	case !ok:
	case luminance(scheme.background) < 0.5:
		dark = id
	default:
		light = id
	}
	return dark, light
}

// rebuildTerminalLook derives the terminal's palette from the window palette,
// the chosen scheme and the highlight rules, and starts a new epoch so every
// prepared line is built again with it.
func (state *State) rebuildTerminalLook() {
	previous := state.pal
	var previousPalette palette
	if previous != nil {
		previousPalette = *previous
	}
	basePal := state.terminalSchemeAppearance().palette()
	schemeID := state.activeScheme()
	if state.schemePreview.shown != "" {
		schemeID = state.schemePreview.shown
	}
	if scheme, ok := state.schemeByID(schemeID); ok {
		if state.appearanceFollowTerminal {
			state.uiPal = paletteFromScheme(basePal, scheme)
			state.pal = &state.uiPal
		} else {
			state.pal = basePal
		}
		if state.appearanceMode == appearanceCustom {
			state.pal = state.applicationTheme.palette()
		}
		state.theme = state.pal.theme()
		look := *state.pal
		look.dark = luminance(scheme.background) < 0.5
		look.terminal = gfx.RGB(scheme.background[0], scheme.background[1], scheme.background[2])
		look.termFG = gfx.RGB(scheme.foreground[0], scheme.foreground[1], scheme.foreground[2])
		look.cursor = gfx.RGB(scheme.cursor[0], scheme.cursor[1], scheme.cursor[2])
		look.ansi = scheme.ansi
		look.selection = schemeRGB(scheme.selection)
		look.selectionText = schemeRGB(scheme.selectionText)
		look.customSelection = scheme.customSelection
		look.highlight = state.highlights
		look.intense = state.terminalIntense
		state.termEpoch++
		look.epoch = state.termEpoch
		state.termPal = look
	} else {
		state.pal = basePal
		if state.appearanceMode == appearanceCustom {
			state.pal = state.applicationTheme.palette()
		}
		state.theme = state.pal.theme()
		look := *state.pal
		look.dark, look.terminal = basePal.dark, basePal.terminal
		look.termFG, look.cursor, look.ansi = basePal.text, basePal.cursor, basePal.ansi
		look.highlight = state.highlights
		look.intense = state.terminalIntense
		state.termEpoch++
		look.epoch = state.termEpoch
		state.termPal = look
	}
	state.rebuildSyntaxColors()
	for index := range state.sessions {
		state.reportTerminalColors(state.sessions[index].term)
	}
	if login := state.ai.login; login != nil {
		state.reportTerminalColors(login.term)
	}
	if previous != nil && previousPalette != *state.pal {
		if state.sftpWorkspace != nil && !state.sftpWorkspace.closed {
			state.invalidateSFTPWindows()
		}
		state.invalidateRemoteToolsWindows()
	}
}

func mixColor(a, b gfx.Color, t float32) gfx.Color {
	return gfx.Color{
		Red:   a.Red + (b.Red-a.Red)*t,
		Green: a.Green + (b.Green-a.Green)*t,
		Blue:  a.Blue + (b.Blue-a.Blue)*t,
		Alpha: a.Alpha + (b.Alpha-a.Alpha)*t,
	}
}

func paletteFromScheme(fallback *palette, scheme *colorScheme) palette {
	isDark := luminance(scheme.background) < 0.5
	var pal palette
	if isDark {
		pal = darkPalette
	} else {
		pal = lightPalette
	}
	pal.fromTerminalScheme = true
	if fallback != nil {
		pal.hideApplicationBackground = fallback.hideApplicationBackground
	}
	bg := gfx.RGB(scheme.background[0], scheme.background[1], scheme.background[2])
	white := gfx.RGB(255, 255, 255)
	black := gfx.RGB(0, 0, 0)
	pal.terminal = bg
	pal.workspace = bg
	if isDark {
		pal.shell = mixColor(bg, white, 0.04)
		pal.surface = mixColor(bg, white, 0.07)
		pal.surfaceSoft = mixColor(bg, white, 0.11)
		pal.surfaceHot = mixColor(bg, white, 0.19)
		pal.line = mixColor(bg, white, 0.15)
		pal.windowStroke = mixColor(bg, white, 0.22)
		pal.tab = mixColor(bg, white, 0.07)
		pal.tabHover = mixColor(bg, white, 0.12)
		pal.tabActive = mixColor(bg, white, 0.19)
		pal.tabCloseHot = mixColor(bg, white, 0.24)
	} else {
		pal.shell = mixColor(bg, black, 0.05)
		pal.surface = mixColor(bg, white, 0.45)
		pal.surfaceSoft = mixColor(bg, black, 0.04)
		pal.surfaceHot = mixColor(bg, black, 0.10)
		pal.line = mixColor(bg, black, 0.11)
		pal.windowStroke = mixColor(bg, black, 0.18)
		pal.tab = mixColor(bg, black, 0.08)
		pal.tabHover = mixColor(bg, black, 0.03)
		pal.tabActive = mixColor(bg, white, 0.45)
		pal.tabCloseHot = mixColor(bg, black, 0.07)
	}
	return pal
}

// reportTerminalColors tells a terminal the colors it is drawn with, which is
// what it answers a program that asks for them (OSC 10 and 11). Programs such as
// Codex or Helix pick a light or a dark theme from that answer.
func (state *State) reportTerminalColors(t *terminal) {
	if t == nil {
		return
	}
	t.screen.SetDefaultColors(rgb8(state.termPal.termFG), rgb8(state.termPal.terminal))
}

// rgb8 is the 8-bit channels of an opaque color, the inverse of gfx.RGB.
func rgb8(c gfx.Color) [3]uint8 {
	channel := func(v float32) uint8 { return uint8(min(max(v, 0), 1)*255 + 0.5) }
	return [3]uint8{channel(c.Red), channel(c.Green), channel(c.Blue)}
}

func luminance(c [3]uint8) float32 {
	return (0.2126*float32(c[0]) + 0.7152*float32(c[1]) + 0.0722*float32(c[2])) / 255
}

// contrastRatio is the WCAG contrast of two opaque colours: how far apart they are
// on the scale a readability threshold is written on.
func contrastRatio(a, b [3]uint8) float32 {
	relative := func(c [3]uint8) float32 {
		channel := func(v uint8) float32 {
			f := float32(v) / 255
			if f <= 0.03928 {
				return f / 12.92
			}
			return float32(math.Pow(float64((f+0.055)/1.055), 2.4))
		}
		return 0.2126*channel(c[0]) + 0.7152*channel(c[1]) + 0.0722*channel(c[2])
	}
	high, low := relative(a), relative(b)
	if high < low {
		high, low = low, high
	}
	return (high + 0.05) / (low + 0.05)
}

func (state *State) setTerminalScheme(id string) bool {
	id = state.normalizeSchemeID(id)
	if state.activeScheme() == id {
		return false
	}
	state.terminalSchemes[state.terminalSchemeAppearance()] = id
	state.rebuildTerminalLook()
	return true
}

// Scheme cards in Settings.
const (
	schemeCardHeight   = float32(54)
	schemeCardGap      = float32(10)
	schemeColumns      = 4
	schemeCardMinWidth = float32(136) // four swatches and room for the name beside the check
	schemeSearchHeight = float32(38)

	// schemeDrawerNarrow is the body width under which the drawer drops from
	// three cards a row to two.
	schemeDrawerNarrow = float32(470)

	// swatchSize and swatchPitch are the dots that show a scheme's four colors, and
	// the distance from one to the next.
	swatchSize  = float32(12)
	swatchPitch = float32(18)
)

// schemeHits is the place of the controls this file paints.
var schemeHits = tree.Feature("scheme")

var (
	// hitSettingsSchemeList starts the ids of the scheme cards: Default is the
	// base itself, the hand-written built-ins follow, then the embedded
	// community collection, then the user's directory.
	hitSettingsSchemeList = tree.Sub(schemeHits, tree.Name("settings-scheme"))
	// hitSchemeDrawerList starts the ids of the drawer's cards. They are their own
	// identities so a page that declares the quick picks and the drawer together
	// never names two controls with one id.
	hitSchemeDrawerList = tree.Sub(schemeHits, tree.Name("scheme-drawer"))
	hitSchemeSearch     = tree.ID(schemeHits, "scheme-search")
	hitSchemeBrowseAll  = tree.ID(schemeHits, "scheme-browse-all")
)

func schemeHit(index int) gfx.ID { return hitSettingsSchemeList.At(index) }

func schemeDrawerHit(index int) gfx.ID { return hitSchemeDrawerList.At(index) }

// schemeTotal is how many cards the browser has: the hand-written built-ins,
// the embedded community collection and the user's directory.
func (state *State) schemeTotal() int {
	return schemeCount + len(communitySchemes) + len(state.dirSchemes) + len(state.managedSchemes)
}

// schemeAt is the id and name of the card at index, Default first, then the
// hand-written built-ins, the embedded collection and the user's directory.
func (state *State) schemeAt(index int) (id, name string, scheme *colorScheme) {
	if index < schemeCount {
		if index == 0 {
			return defaultSchemeID, state.messages.Tools.SchemeDefault, nil
		}
		scheme = &colorSchemes[index-1]
		return scheme.id, scheme.name, scheme
	}
	index -= schemeCount
	if index < len(communitySchemes) {
		scheme = &communitySchemes[index]
		return scheme.id, scheme.name, scheme
	}
	index -= len(communitySchemes)
	if index < len(state.dirSchemes) {
		scheme = &state.dirSchemes[index]
		return scheme.id, scheme.name, scheme
	}
	index -= len(state.dirSchemes)
	if index >= 0 && index < len(state.managedSchemes) {
		scheme = &state.managedSchemes[index]
		return scheme.id, scheme.name, scheme
	}
	return "", "", nil
}

// paintSchemeSettings is the folded section: quick picks stay on the page and
// the complete collection opens in a drawer.
func (state *State) paintSchemeSettings(page *settingsPage) {
	state.paintSchemePicks(page)
}

// paintSchemePicks shows seven well-known built-ins, Rose Pine Moon from
// the bundled collection and the active scheme when it is not one of those.
func (state *State) paintSchemePicks(page *settingsPage) {
	m, pal := state.messages.Tools, state.pal
	page.group(m.SchemeGroup, func() {
		page.separator()
		// A pick saves the scheme for the look it draws, beside the saved ids of
		// the dark and light looks, so the block is the row of all three.
		page.editing("terminal_scheme", "terminal_scheme_dark", "terminal_scheme_light")
		picks := ui.Column().PadSides(14, settingsRowPadX, 22, settingsRowPadX).EllipsisTooltip(true)
		page.markRow(picks, m.SchemeGroup)
		picks.Children(func() {
			look := m.SchemeLookDark
			if state.terminalSchemeAppearance() == appearanceLight {
				look = m.SchemeLookLight
			}
			ui.Text(look).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(pal.text).LineHeight(20).MarginSides(0, 0, 14, 0)
			ui.Flow().Items(ui.Center).Justify(ui.End).Gap(10).LineGap(6).MarginSides(0, 0, 10, 0).Children(func() {
				ui.Text(m.SchemeQuickPicks).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(pal.text).LineHeight(20).Grow(1).Ellipsis()
				page.button(hitThemeNew, state.messages.Themes.NewTheme, aiButtonOutline, false)
				page.button(hitSchemeBrowseAll, fmt.Sprintf(m.SchemeMoreFmt, state.schemeTotal()), aiButtonOutline, false)
			})
			state.paintSchemeCards(page, state.schemeQuickPicks())
		})
	})
}

// openSchemeBrowser resets the search and opens the complete collection.
func (state *State) openSchemeBrowser() {
	state.schemeBrowserOpen = true
	state.closeSettingsDemo()
	state.schemeFilter = *text.NewEditor("")
	state.scheme.filter = ""
	state.scheme.category = schemeFilterAll
	state.scheme.reset = true
}

// schemeIndexByID finds a card's index by scheme id.
func (state *State) schemeIndexByID(id string) (int, bool) {
	for index := 0; index < state.schemeTotal(); index++ {
		if got, _, _ := state.schemeAt(index); got == id {
			return index, true
		}
	}
	return 0, false
}

// communitySchemeIndexByName finds a card in the embedded collection by name.
func (state *State) communitySchemeIndexByName(name string) (int, bool) {
	for index := range communitySchemes {
		if communitySchemes[index].name == name {
			return schemeCount + index, true
		}
	}
	return 0, false
}

// schemePreview holds the menu's transient look independently of saved choices.
type schemePreview struct {
	on       bool
	keep     bool
	shown    string
	hovered  string
	sawHover bool
}

// beginSchemePreview starts a preview or clears the previous paint's hover.
func (state *State) beginSchemePreview() {
	preview := &state.schemePreview
	if !preview.on {
		*preview = schemePreview{on: true}
		return
	}
	preview.sawHover = false
	preview.hovered = ""
}

// finishSchemePreview restores the selected scheme when the menu closes.
func (state *State) finishSchemePreview() {
	preview := &state.schemePreview
	if !preview.on {
		return
	}
	shown := preview.shown
	*preview = schemePreview{}
	if shown == "" {
		return
	}
	state.rebuildTerminalLook()
	if canvas := ui.Canvas(); canvas != nil {
		canvas.RequestFrame()
	}
}

// followSchemePreview wears the hovered scheme, or the original one when the
// pointer is not on a scheme row. The terminal for this paint was already
// drawn, so a change asks for the frame that shows it.
func (state *State) followSchemePreview() {
	preview := &state.schemePreview
	if !preview.on || preview.keep {
		return
	}
	want := ""
	if preview.sawHover {
		want = preview.hovered
	}
	if preview.shown == want {
		return
	}
	preview.shown = want
	state.rebuildTerminalLook()
	if canvas := ui.Canvas(); canvas != nil {
		canvas.RequestFrame()
	}
}

// declareToolbarSchemeMenu lists the terminal color schemes in the theme
// button's menu. The hand-written built-ins stay in this menu, few enough that
// the terminal beside it stays in view. The longer collections open beside the
// row, so opening the menu does not cover the terminal with every scheme at once.
// Resting on a row previews that scheme; choosing the row keeps it.
func (state *State) declareToolbarSchemeMenu(menu *ui.MenuItems) {
	menu.WidthRange(168, 280)
	m := state.messages.Tools
	active := state.activeScheme()
	menu.Label(m.SchemeBuiltin)
	for index := 0; index < schemeCount; index++ {
		state.schemeMenuItem(menu, index, active)
	}
	dark, light := state.communitySchemeIndices()
	state.schemeMenuGroup(menu, fmt.Sprintf("%s (%s)", m.SchemeCommunity, m.SchemeDark), dark, active)
	state.schemeMenuGroup(menu, fmt.Sprintf("%s (%s)", m.SchemeCommunity, m.SchemeLight), light, active)
	state.schemeMenuGroup(menu, m.SchemeMine, state.userSchemeIndices(), active)
}

// schemeMenuGroup adds one collection as a submenu. An empty collection, such as
// a data folder that holds no scheme files, adds nothing.
func (state *State) schemeMenuGroup(menu *ui.MenuItems, title string, indices []int, active string) {
	if len(indices) == 0 {
		return
	}
	menu.Sub(title, func(sub *ui.MenuItems) {
		sub.WidthRange(168, 280)
		for _, index := range indices {
			state.schemeMenuItem(sub, index, active)
		}
	})
}

// schemeMenuItem adds one scheme as a radio row. The pointer resting on it
// previews the scheme; choosing the row keeps it for the look that is showing
// and leaves the other look's scheme alone.
func (state *State) schemeMenuItem(menu *ui.MenuItems, index int, active string) {
	id, name, _ := state.schemeAt(index)
	if id == "" {
		return
	}
	item := menu.Item(name).Chosen(id == active)
	if canvas := ui.Canvas(); canvas != nil && canvas.Hovered() == item.ID() {
		state.schemePreview.sawHover = true
		state.schemePreview.hovered = id
	}
	if item.Clicked() {
		state.schemePreview.keep = true
		schemeID := id
		ui.After(func() {
			shown := state.schemePreview.shown
			state.schemePreview.shown = ""
			if !state.setTerminalScheme(schemeID) && shown != "" {
				state.rebuildTerminalLook()
			}
			state.save()
		})
	}
}

// 首页保留两行推荐配色，第三行展示最近创建的四个自定义主题。
func (state *State) schemeQuickPicks() []int {
	preferred := []string{defaultSchemeID, "windows-terminal", "dracula", "nord", "one-dark", "tokyo-night", "gruvbox-dark"}
	picks := make([]int, 0, schemeColumns*2)
	seen := map[int]bool{}
	add := func(index int, ok bool) {
		if ok && !seen[index] {
			seen[index] = true
			picks = append(picks, index)
		}
	}
	for _, id := range preferred {
		index, ok := state.schemeIndexByID(id)
		add(index, ok)
	}
	if index, ok := state.communitySchemeIndexByName("Rose Pine Moon"); ok {
		add(index, ok)
	}
	for index := 0; index < schemeCount && len(picks) < schemeColumns*2; index++ {
		add(index, true)
	}
	for i := len(state.managedSchemes) - 1; i >= 0 && len(picks) < schemeColumns*3; i-- {
		index, ok := state.schemeIndexByID(state.managedSchemes[i].id)
		add(index, ok)
	}
	return picks
}

// paintSchemeCards fits up to four cards per row. An incomplete last row keeps
// its cards the width of the others.
func (state *State) paintSchemeCards(page *settingsPage, indices []int) {
	room := page.width - 2*settingsRowPadX
	columns := min(schemeColumns, max(1, int((room+schemeCardGap)/(schemeCardMinWidth+schemeCardGap))))
	for start := 0; start < len(indices); start += columns {
		end := min(start+columns, len(indices))
		ui.Row().Height(schemeCardHeight).Gap(schemeCardGap).MarginSides(0, 0, schemeCardGap, 0).Children(func() {
			for _, index := range indices[start:end] {
				state.declareScheme(page, index)
			}
			for pad := end - start; pad < columns; pad++ {
				ui.Spacer().Basis(0)
			}
		})
	}
}

// communitySchemeIndices splits the embedded collection into dark and light
// cards by the depth of their background.
func (state *State) communitySchemeIndices() (dark, light []int) {
	for index := range communitySchemes {
		card := schemeCount + index
		if luminance(communitySchemes[index].background) < 0.5 {
			dark = append(dark, card)
		} else {
			light = append(light, card)
		}
	}
	return dark, light
}

// userSchemeIndices lists the cards from the data folder's schemes directory.
func (state *State) userSchemeIndices() []int {
	indices := make([]int, 0, len(state.dirSchemes)+len(state.managedSchemes))
	base := schemeCount + len(communitySchemes)
	for i := len(state.managedSchemes) - 1; i >= 0; i-- {
		indices = append(indices, base+len(state.dirSchemes)+i)
	}
	for i := range state.dirSchemes {
		indices = append(indices, base+i)
	}
	return indices
}

// schemesMatching lists the cards whose name holds every word of the filter.
func (state *State) schemesMatching(filter string) []int {
	var matches []int
	for index := 0; index < state.schemeTotal(); index++ {
		if _, name, _ := state.schemeAt(index); schemeMatches(name, filter) {
			matches = append(matches, index)
		}
	}
	return matches
}

func schemeMatches(name, filter string) bool {
	name = strings.ToLower(name)
	for _, word := range strings.Fields(filter) {
		if !strings.Contains(name, word) {
			return false
		}
	}
	return true
}

// schemeUI is the complete-collection drawer's state. The drawer and its
// controls are declared in the workbench page; what it keeps here is the search
// field, the scroll area, and the filter its last declaration ranked.
type schemeUI struct {
	category schemeCategory
	field    ui.Field
	bound    bool
	body     gfx.Rect
	scroll   ui.Box
	filter   string
	reset    bool
}

// declareSchemeDrawer declares the complete collection as a Drawer of the
// settings page: a left-hand panel whose search, hint and cards are page
// elements. The settings page behind it keeps the height of the quick picks.
func (state *State) declareSchemeDrawer() {
	if !state.schemeBrowserOpen {
		return
	}
	m, scheme := state.messages.Tools, &state.scheme
	if !scheme.bound {
		// The drawer's search is a page field now; bind it to the editor the
		// application already reads, as the quick picks' page does for its own.
		scheme.field.Bind(&state.schemeFilter)
		scheme.bound = true
	}
	bounds := ui.PageBounds()
	extent := min(max(bounds.Width*0.40, 420), 560)
	// The body is the panel's inner width, the extent less its padding: the same
	// room the drawer's own layout gives it.
	bodyWidth := extent - 2*state.Theme().Metrics.PadSurface
	columns := 3
	if bodyWidth < schemeDrawerNarrow {
		columns = 2
	}
	ui.Drawer(&state.schemeBrowserOpen, m.SchemeAll, ui.DrawerSpec{
		Side: ui.DrawerLeft, Size: extent,
		InitialFocus: hitSchemeSearch,
	}, func() {
		state.declareSchemeDrawerBody(columns)
	}, nil)
}

// declareSchemeDrawerBody declares the drawer's page: the search field, the data
// folder's hint and the complete collection in a scroll area.
func (state *State) declareSchemeDrawerBody(columns int) {
	m, pal := state.messages.Tools, state.pal
	scheme := &state.scheme
	body := ui.Column().Fill().DrawOver(func(d *ui.DrawContext) { scheme.body = d.Rect })
	body.Children(func() {
		ui.TextField(&scheme.field, m.SchemeSearchPlaceholder, fmt.Sprintf(m.SchemeSearchInFmt, state.schemeTotal()), ui.WithID(hitSchemeSearch)).
			Icon(lucideIcons[iconSearch]).Height(schemeSearchHeight).FillWidth().MarginSides(0, 0, 10, 0).Shrink(0)
		state.declareSchemeCategoryFilter()
		ui.Paragraph(fmt.Sprintf(m.SchemeDirHintFmt, state.schemesDir()), 2).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(18).MarginSides(0, 0, 8, 0)
		scroll := ui.Scroll().Grow(1).Basis(0)
		scheme.scroll = scroll
		scroll.Children(func() {
			filter := strings.ToLower(strings.TrimSpace(scheme.field.Text()))
			if filter != "" {
				matches := state.filteredSchemeIndices(filter)
				ui.Text(fmt.Sprintf(m.SchemeResultsFmt, len(matches))).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(pal.text).LineHeight(20).MarginSides(0, 0, 8, 0)
				if len(matches) == 0 {
					ui.Text(m.SchemeNoMatches).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(20)
					return
				}
				state.paintSchemeDrawerCards(matches, columns)
				ui.Spacer().Height(10)
				return
			}
			for _, group := range state.schemeDrawerGroups() {
				if scheme.category == schemeFilterAll || scheme.category == group.category {
					state.paintSchemeDrawerGroup(fmt.Sprintf("%s (%d)", group.title, len(group.indices)), group.indices, columns)
				}
			}
			ui.Spacer().Height(10)
		})
	})
	filter := strings.ToLower(strings.TrimSpace(scheme.field.Text()))
	if scheme.reset || filter != scheme.filter {
		scheme.reset = false
		scheme.filter = filter
		scheme.scroll.ScrollState().ScrollTo(0)
		if canvas := ui.Canvas(); canvas != nil {
			canvas.RequestFrame()
		}
	}
}

// paintSchemeDrawerGroup titles one group of drawer cards and lays it out.
func (state *State) paintSchemeDrawerGroup(title string, indices []int, columns int) {
	if len(indices) == 0 {
		return
	}
	ui.Text(title).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(state.pal.text).LineHeight(20).MarginSides(0, 0, 8, 0)
	state.paintSchemeDrawerCards(indices, columns)
}

// paintSchemeDrawerCards lays the drawer's cards out in the given number of
// columns; a partial last row keeps the cards as wide as the others.
func (state *State) paintSchemeDrawerCards(indices []int, columns int) {
	for start := 0; start < len(indices); start += columns {
		end := min(start+columns, len(indices))
		ui.Row().Height(schemeCardHeight).Gap(schemeCardGap).MarginSides(0, 0, schemeCardGap, 0).Children(func() {
			for _, index := range indices[start:end] {
				state.declareSchemeDrawerCard(index)
			}
			for pad := end - start; pad < columns; pad++ {
				ui.Spacer().Basis(0)
			}
		})
	}
}

// declareSchemeDrawerCard declares one card in the drawer: its name, the four colors
// it gives the terminal, on its own background, and its pointer target. The
// swatches are painted by the card's own slot, so they scroll with it.
func (state *State) declareSchemeDrawerCard(index int) {
	pal := state.pal
	id, name, scheme := state.schemeAt(index)
	selected := state.activeScheme() == id
	background, foreground, swatches := pal.terminal, pal.text, [4]gfx.Color{pal.danger, pal.success, pal.warning, pal.accent}
	if scheme != nil {
		background = gfx.RGB(scheme.background[0], scheme.background[1], scheme.background[2])
		foreground = gfx.RGB(scheme.foreground[0], scheme.foreground[1], scheme.foreground[2])
		for slot, ansi := range [4]int{9, 10, 11, 12} {
			swatches[slot] = gfx.RGB(scheme.ansi[ansi][0], scheme.ansi[ansi][1], scheme.ansi[ansi][2])
		}
	}
	border := withAlpha(pal.line, 0.9)
	width := float32(1)
	if selected {
		border, width = pal.accent, 2
	}
	card := ui.Column().Grow(1).Basis(0).PadSides(7-width, 10-width, 0, 10-width).Background(background).Radius(radius.popup).Border(width, border)
	card.Children(func() {
		ui.Row().Items(ui.Center).MarginSides(0, 0, 6, 0).Children(func() {
			ui.Paragraph(name, 1).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(foreground).LineHeight(18).Grow(1)
			if selected {
				ui.Icon(lucideIcons[iconCheck]).Size(14, 14).Color(foreground).Shrink(0)
			}
		})
		ui.Slot().Size(swatchPitch*3+swatchSize, swatchSize).Shrink(0).Draw(func(d *ui.DrawContext) {
			for slot, color := range swatches {
				d.Canvas.Rounded(gfx.Rect{X: d.Rect.X + float32(slot)*swatchPitch, Y: d.Rect.Y, Width: swatchSize, Height: swatchSize}, swatchSize/2, color)
			}
		})
	})
	card.HitWith(schemeDrawerHit(index), name, gfx.HitOptions{Role: gfx.RoleButton, Selected: selected})
	state.declareSchemeContextMenu(card, id)
}

// declareScheme declares one color scheme's card: its name and the four colors
// it gives the terminal, on its own background.
func (state *State) declareScheme(page *settingsPage, index int) {
	pal := state.pal
	id, name, scheme := state.schemeAt(index)
	selected := state.activeScheme() == id
	background, foreground, swatches := pal.terminal, pal.text, [4]gfx.Color{pal.danger, pal.success, pal.warning, pal.accent}
	if scheme != nil {
		background = gfx.RGB(scheme.background[0], scheme.background[1], scheme.background[2])
		foreground = gfx.RGB(scheme.foreground[0], scheme.foreground[1], scheme.foreground[2])
		for slot, ansi := range [4]int{9, 10, 11, 12} {
			swatches[slot] = gfx.RGB(scheme.ansi[ansi][0], scheme.ansi[ansi][1], scheme.ansi[ansi][2])
		}
	}
	border := withAlpha(pal.line, 0.9)
	width := float32(1)
	if selected {
		border, width = pal.accent, 2
	}
	card := ui.Column().Grow(1).Basis(0).PadSides(7-width, 10-width, 0, 10-width).Background(background).Radius(radius.popup).Border(width, border)
	card.Children(func() {
		// The border is the window's accent, which can be the card's own color, so
		// the choice is also marked with a check in the card's text color: that one
		// always reads on the card.
		ui.Row().Items(ui.Center).MarginSides(0, 0, 6, 0).Children(func() {
			ui.Text(name).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(foreground).LineHeight(18).Grow(1).Ellipsis()
			if selected {
				ui.Icon(lucideIcons[iconCheck]).Size(14, 14).Color(foreground).Shrink(0)
			}
		})
		view := &state.settings
		view.colors = append(view.colors, swatches[:]...)
		page.add(settingsControl{kind: controlSwatches, slot: ui.Slot().Size(swatchPitch*3+swatchSize, swatchSize).Shrink(0), first: len(view.colors) - len(swatches), count: len(swatches)})
	})
	card.HitWith(schemeHit(index), name, gfx.HitOptions{Role: gfx.RoleButton, Selected: selected})
	state.declareSchemeContextMenu(card, id)
}
