package workbench

import (
	"slices"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/sshconn"
)

var hitAlgorithmGroup = tree.Sub(hostProtocolUiHits, tree.Name("algorithm-group"))

type hostAlgorithmGroup struct {
	options gfx.Scope
	names   []string
}

// The picker offers exactly what this build can negotiate. Give each family
// its own scope so an old hit can't select a different algorithm on expansion.
var hostAlgorithmGroups = func() [4]hostAlgorithmGroup {
	all := sshconn.CompatibleAlgorithms()
	return [...]hostAlgorithmGroup{
		{tree.Sub(hitAlgorithmGroup, tree.Name("key-exchange")), all.KeyExchanges},
		{tree.Sub(hitAlgorithmGroup, tree.Name("cipher")), all.Ciphers},
		{tree.Sub(hitAlgorithmGroup, tree.Name("mac")), all.MACs},
		{tree.Sub(hitAlgorithmGroup, tree.Name("host-key")), all.HostKeys},
	}
}()

type hostAlgorithmPicker struct {
	expanded gfx.Scope
	headers  [len(hostAlgorithmGroups)]ui.Box
	// Cache the tokens only until the editable field changes.
	list     string
	selected []string
}

const algorithmRowHeight = 32

func (p *hostAlgorithmPicker) height() float32 {
	rows := len(hostAlgorithmGroups)
	for _, group := range hostAlgorithmGroups {
		if group.options == p.expanded {
			rows += len(group.names)
		}
	}
	return float32(rows * algorithmRowHeight)
}

func (state *State) declareHostAlgorithmPicker(c ui.C) {
	editor, m := &state.editor, &state.messages.Tools
	p := &editor.form.algoPicker
	if list := editor.algorithms.String(); p.list != list {
		p.list, p.selected = list, sshconn.AlgorithmNames(list)
	}
	labels := [...]string{m.AlgoKeyExchange, m.AlgoCiphers, m.AlgoMACs, m.AlgoHostKeys}
	for i, group := range hostAlgorithmGroups {
		open := group.options == p.expanded
		label := labels[i]
		header := ui.Row(c).FillWidth().Height(algorithmRowHeight).Items(ui.Center).Gap(8).
			Radius(radius.control).Hover(ui.Look{}.Background(state.pal.surfaceSoft)).Focus(ui.Look{}.Ring(1.5, state.pal.focus)).
			HitWith(hitAlgorithmGroup.At(i), label, gfx.HitOptions{Role: gfx.RoleButton, Expandable: true, Expanded: open})
		header.Children(func() {
			chevron := iconChevronRight
			if open {
				chevron = iconChevronDown
			}
			ui.Icon(c, lucideIcons[chevron]).Size(14, 14).Color(state.pal.muted)
			ui.Text(c, label).FontSize(metrics.FontSizeM).Color(state.pal.text)
		})
		p.headers[i] = header
		if open {
			for j, name := range group.names {
				state.declareDialogCheck(c, group.options.At(j), name, slices.Contains(p.selected, name), algorithmRowHeight-dialogCheckHeight, 0)
			}
		}
	}
}

func (state *State) clickHostAlgorithmPicker(id gfx.ID) bool {
	editor := &state.editor
	if editor.protocol != protocolSSH || editor.algoMode != algoCustom || !editor.advancedOpen {
		return false
	}
	p := &editor.form.algoPicker
	index, indexed := id.Name().Index()
	if !indexed {
		return false
	}
	if id.Scope() == hitAlgorithmGroup && index < len(hostAlgorithmGroups) {
		group := hostAlgorithmGroups[index].options
		if p.expanded == group {
			p.expanded = 0
		} else {
			p.expanded = group
		}
		return true
	}
	for _, group := range hostAlgorithmGroups {
		if id.Scope() != group.options || p.expanded != group.options || index >= len(group.names) {
			continue
		}
		name := group.names[index]
		list := sshconn.AlgorithmNames(editor.algorithms.String())
		if slices.Contains(list, name) {
			list = slices.DeleteFunc(list, func(s string) bool { return s == name })
		} else {
			list = append(list, name)
		}
		editor.algorithms.ReplaceRange(text.Range{End: editor.algorithms.RuneCount()}, strings.Join(list, ", "))
		return true
	}
	return false
}
