package workbench

import (
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"motty/internal/workbench/icons"
)

// A snippet may be listed with a glyph of its own so commands in one group stay
// apart at a glance. The automatic glyph is the command mark the list always
// used, and what a snippet without a chosen icon keeps.

type snippetIcon uint8

const (
	snippetIconAuto snippetIcon = iota
	snippetIconTerminal
	snippetIconCode
	snippetIconRun
	snippetIconTools
	snippetIconFile
	snippetIconFolder
	snippetIconArchive
	snippetIconServer
	snippetIconNetwork
	snippetIconKey
)

var cachedSnippetIconChoices = []snippetIcon{
	snippetIconAuto, snippetIconTerminal, snippetIconCode, snippetIconRun, snippetIconTools,
	snippetIconFile, snippetIconFolder, snippetIconArchive, snippetIconServer, snippetIconNetwork, snippetIconKey,
}

// snippetIconChoices are the glyphs the editor offers, in order.
func snippetIconChoices() []snippetIcon {
	return cachedSnippetIconChoices
}

func (icon snippetIcon) String() string {
	switch icon {
	case snippetIconTerminal:
		return "terminal"
	case snippetIconCode:
		return "code"
	case snippetIconRun:
		return "run"
	case snippetIconTools:
		return "tools"
	case snippetIconFile:
		return "file"
	case snippetIconFolder:
		return "folder"
	case snippetIconArchive:
		return "archive"
	case snippetIconServer:
		return "server"
	case snippetIconNetwork:
		return "network"
	case snippetIconKey:
		return "key"
	default:
		return "auto"
	}
}

// saved is the name a snippet's icon is stored under. The automatic icon is
// absent, as it was before an icon could be chosen, so a snippet that kept it
// does not have to be written again.
func (icon snippetIcon) saved() string {
	if icon == snippetIconAuto {
		return ""
	}
	return icon.String()
}

// parseSnippetIcon is the icon a saved name means; an unknown name falls back to
// the automatic one, as a snippet from before icons did.
func parseSnippetIcon(value string) (snippetIcon, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "auto":
		return snippetIconAuto, true
	case "terminal":
		return snippetIconTerminal, true
	case "code":
		return snippetIconCode, true
	case "run":
		return snippetIconRun, true
	case "tools":
		return snippetIconTools, true
	case "file":
		return snippetIconFile, true
	case "folder":
		return snippetIconFolder, true
	case "archive":
		return snippetIconArchive, true
	case "server":
		return snippetIconServer, true
	case "network":
		return snippetIconNetwork, true
	case "key":
		return snippetIconKey, true
	default:
		return snippetIconAuto, false
	}
}

// snippetIconFrom is the icon a saved name means; an unknown name is automatic.
func snippetIconFrom(value string) snippetIcon {
	icon, _ := parseSnippetIcon(value)
	return icon
}

// snippetIconLabel is the name of an icon in the editor's list.
func (state *State) snippetIconLabel(icon snippetIcon) string {
	m := state.messages
	switch icon {
	case snippetIconTerminal:
		return m.IconTerminal
	case snippetIconCode:
		return m.IconCode
	case snippetIconRun:
		return m.IconPlay
	case snippetIconTools:
		return m.IconWrench
	case snippetIconFile:
		return m.IconFile
	case snippetIconFolder:
		return m.IconFolder
	case snippetIconArchive:
		return m.IconArchive
	case snippetIconServer:
		return m.IconServer
	case snippetIconNetwork:
		return m.IconGlobe
	case snippetIconKey:
		return m.IconKey
	default:
		return m.IconAuto
	}
}

// snippetIconArt is what an icon looks like in the list and the editor.
func (state *State) snippetIconArt(icon snippetIcon) gfx.Icon {
	switch icon {
	case snippetIconTerminal:
		return icons.Terminal
	case snippetIconCode:
		return icons.CodeXml
	case snippetIconRun:
		return icons.Play
	case snippetIconTools:
		return icons.Wrench
	case snippetIconFile:
		return icons.File
	case snippetIconFolder:
		return icons.FolderOpen
	case snippetIconArchive:
		return icons.Archive
	case snippetIconServer:
		return icons.Server
	case snippetIconNetwork:
		return icons.Globe
	case snippetIconKey:
		return icons.Key
	default:
		return icons.Zap
	}
}

// declareSnippetIconPicker declares the snippet's icon as a select over the
// fixed choices, each option painted with the glyph it stands for.
func (state *State) declareSnippetIconPicker(c ui.C, entry *snippet) {
	inline, m := &state.snippets.inline, state.messages
	choices := snippetIconChoices()
	inline.iconChoice = entry.Icon
	inline.iconIcons = inline.iconIcons[:0]
	for _, choice := range choices {
		inline.iconIcons = append(inline.iconIcons, state.snippetIconArt(choice))
	}
	ui.FormField(c, &inline.iconForm, m.FieldIcon).FillWidth().Height(dialogRowHeight(c.Theme())).Children(func() {
		selectBox := ui.Select(c, &inline.iconChoice, choices, state.snippetIconLabel).Label(m.FieldIcon).Icons(inline.iconIcons)
		if selectBox.Changed() {
			state.setInlineSnippetIcon(inline.iconChoice)
		}
	})
}

// setInlineSnippetIcon gives the snippet being edited its chosen icon. A new
// snippet keeps it in its draft until the name and command are saved.
func (state *State) setInlineSnippetIcon(icon snippetIcon) {
	form := &state.snippets
	inline := &form.inline
	if inline.draft {
		inline.loadedSnap.Icon = icon
		return
	}
	if form.selected < 0 || form.selected >= len(form.list) {
		return
	}
	form.list[form.selected].Icon = icon
	inline.loadedSnap.Icon = icon
	state.save()
}
