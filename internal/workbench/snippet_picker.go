package workbench

import (
	"slices"
	"strconv"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
)

// openSnippetPicker lists the saved snippets in the command palette's list, to
// send one to the active terminal. The list is searchable by name, shortcut and
// command, so it stays usable with the many snippets the Snippets page allows.
func (state *State) openSnippetPicker() {
	if state.modal != modalNone {
		return
	}
	palette := &state.commandPalette
	palette.connect, palette.snippets, palette.switchSession = false, true, 0
	state.modal = modalCommandPalette
	palette.search = text.Editor{}
	palette.filtered = false
	palette.expandedGroups = palette.expandedGroups[:0]
	state.snippetSend.resetDraft()
	state.snippetSend.noRun = false
	state.rebuildCommandPalette()
}

// openSnippetPickerAt opens the snippet picker on the snippet at index, with its
// group open and its row selected. The completion list uses it for a quick
// command that cannot be typed as one line and has no template variable: the
// row hands the command here, so the user confirms the send instead of the
// automatic list running it (#2156). A templated command goes to its own
// variable dialog directly, which asks for the values and shows the preview.
func (state *State) openSnippetPickerAt(index int) {
	if index < 0 || index >= len(state.snippets.list) || state.modal != modalNone {
		return
	}
	// The send form's sticky target can replace the snippet list with the
	// terminal choices. A command picked from one terminal's line goes to that
	// terminal, so the list it names must be the one shown.
	state.snippetSend.target = sendCurrent
	state.openSnippetPicker()
	if state.modal != modalCommandPalette || !state.commandPalette.snippets {
		return
	}
	palette := &state.commandPalette
	group := state.snippets.list[index].Group
	for parent := group; parent != ""; parent = snippetGroupParent(parent) {
		key := strings.ToLower(parent)
		if !palette.groupExpanded(key) {
			palette.expandedGroups = append(palette.expandedGroups, key)
		}
	}
	state.rebuildCommandPalette()
	palette.selectTarget(hitSnippetSendList.At(index))
	palette.follow()
}

func (palette *commandPalette) selectTarget(target gfx.ID) {
	for row, visible := range palette.visible {
		if palette.entries[visible].target != target {
			continue
		}
		palette.selected = row
		return
	}
}

func (palette *commandPalette) groupExpanded(key string) bool {
	return slices.Contains(palette.expandedGroups, key)
}

// groupAncestorsExpanded reports whether every ancestor folder of path is open.
// A top-level group has no ancestors and is always visible in the picker tree.
func (palette *commandPalette) groupAncestorsExpanded(path string) bool {
	for parent := snippetGroupParent(path); parent != ""; parent = snippetGroupParent(parent) {
		if !palette.groupExpanded(strings.ToLower(parent)) {
			return false
		}
	}
	return true
}

// foldSnippetGroup opens or closes one group of the picker and keeps the list
// where it was, with the group's row still the one selected.
func (state *State) foldSnippetGroup(key string, expand bool) {
	palette := &state.commandPalette
	if palette.groupExpanded(key) == expand {
		return
	}
	if expand {
		palette.expandedGroups = append(palette.expandedGroups, key)
	} else {
		palette.expandedGroups = slices.DeleteFunc(palette.expandedGroups, func(open string) bool { return open == key })
	}
	scroll := palette.scroll
	state.rebuildCommandPalette()
	for row, index := range palette.visible {
		if palette.entries[index].foldKey == key {
			palette.selected = row
			break
		}
	}
	palette.scroll = min(max(scroll, 0), palette.maxScroll())
	if palette.scrollState != nil {
		palette.scrollState.ScrollTo(palette.scroll)
	}
}

// rebuildSnippetPicker fills the palette with the snippets; choosing one sends it
// like the palette's own snippet entries do. With none saved, the one row leads
// to the Snippets page where one is added.
func (state *State) rebuildSnippetPicker() {
	state.commandPalette.treeMode = state.snippetSend.target != sendChosen
	if state.snippetSend.target == sendChosen {
		state.rebuildSendTargetPicker()
		return
	}
	palette := &state.commandPalette
	// The bar's show/hide checkbox is chrome of the picker, declared above the
	// search field. Nothing here belongs to the searchable list: the entries
	// are snippets only, so a query never has to account for a setting.
	// folded is set while a group or any of its ancestors is closed: its
	// snippets still answer a search without appearing in the unfiltered tree.
	batch := state.snippetSend.target == sendAll
	add := func(index int, depth uint8, folded bool) {
		entry := &state.snippets.list[index]
		if batch && !entry.canCompose() {
			return
		}
		palette.addDetailed(entry.Name, state.snippetTargetDetail(entry), hitSnippetSendList.At(index))
		last := &palette.entries[len(palette.entries)-1]
		last.setSnippet(entry)
		last.recencyHint = entry.Name + "\n" + entry.preview(true)
		last.searchOnly = folded
		last.depth = depth
	}
	header := func(label, key string, count int, depth uint8) {
		palette.addHeader(label, strconv.Itoa(count))
		last := &palette.entries[len(palette.entries)-1]
		last.foldKey, last.expanded, last.depth = key, palette.groupExpanded(key), depth
	}
	form := &state.snippets
	if len(form.groups) == 0 {
		for index := range form.list {
			add(index, 0, false)
		}
	} else {
		// With groups, the unfiltered list is a collapsible tree in pre-order,
		// the ungrouped last; a search drops the headings and still matches
		// every snippet and its full group path.
		// Group counts include descendants. In batch mode omit groups that
		// contain only commands tied to a host or a background job.
		var eligible map[string]int
		if batch {
			eligible = make(map[string]int)
			for i := range form.list {
				entry := &form.list[i]
				if entry.canCompose() {
					for path := entry.Group; path != ""; path = snippetGroupParent(path) {
						eligible[strings.ToLower(path)]++
					}
				}
			}
		}
		children := make(map[string][]string)
		for _, group := range form.groups {
			parent := strings.ToLower(snippetGroupParent(group))
			children[parent] = append(children[parent], group)
		}
		var visit func(string)
		visit = func(parent string) {
			for _, group := range children[strings.ToLower(parent)] {
				key, depth := strings.ToLower(group), snippetGroupDepth(group)
				count := form.groupCounts[group]
				if batch {
					count = eligible[key]
					if count == 0 {
						continue
					}
				}
				if palette.groupAncestorsExpanded(group) {
					header(snippetGroupLeaf(group), key, count, depth)
				}
				visit(group)
				folded := !palette.groupAncestorsExpanded(group) || !palette.groupExpanded(key)
				for index := range form.list {
					if sameSnippetGroup(form.list[index].Group, group) {
						add(index, depth+1, folded)
					}
				}
			}
		}
		visit("")
		if form.hasUngrouped {
			for index := range form.list {
				if form.list[index].Group == "" {
					add(index, 0, false)
				}
			}
		}
	}
	if len(state.snippets.list) == 0 {
		palette.add(state.messages.Tools.SnippetPickerAdd, hitSnippets)
	}
	palette.rawQuery = ""
	palette.query = ""
	palette.filtered = false
	state.refreshCommandPalette()
}
