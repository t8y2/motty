package workbench

import (
	"slices"
	"strconv"
	"strings"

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
	palette.connect, palette.snippets = false, true
	state.modal = modalCommandPalette
	palette.search = text.Editor{}
	palette.filtered = false
	palette.expandedGroups = palette.expandedGroups[:0]
	state.snippetSend.input = text.Editor{}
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
	if group == "" {
		if !palette.groupExpanded(ungroupedFoldKey) {
			palette.expandedGroups = append(palette.expandedGroups, ungroupedFoldKey)
		}
	}
	for parent := group; parent != ""; parent = snippetGroupParent(parent) {
		key := strings.ToLower(parent)
		if !palette.groupExpanded(key) {
			palette.expandedGroups = append(palette.expandedGroups, key)
		}
	}
	state.rebuildCommandPalette()
	target := hitSnippetSendList.At(index)
	for row, visible := range palette.visible {
		if palette.entries[visible].target != target {
			continue
		}
		palette.selected = row
		palette.follow()
		return
	}
}

// ungroupedFoldKey names the fold of the snippets that belong to no group; no
// group name can be it, because a group name holds no control characters.
const ungroupedFoldKey = "\x00"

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
	form := &state.snippets
	active, _ := state.sessionByIDPointer(state.activeSessionID)
	visible := make([]bool, len(form.list))
	visibleCount := 0
	for index := range form.list {
		visible[index] = active == nil || snippetAppliesTo(form.list[index], active)
		if visible[index] {
			visibleCount++
		}
	}
	groupCount := func(group string) int {
		count := 0
		for index := range form.list {
			if visible[index] && snippetGroupWithin(form.list[index].Group, group) {
				count++
			}
		}
		return count
	}
	// The bar's show/hide checkbox is chrome of the picker, declared above the
	// search field. Nothing here belongs to the searchable list: the entries
	// are snippets only, so a query never has to account for a setting.
	// folded is set while a group or any of its ancestors is closed: its
	// snippets still answer a search without appearing in the unfiltered tree.
	folded := false
	add := func(index int, depth uint8) {
		if !visible[index] {
			return
		}
		entry := &state.snippets.list[index]
		palette.addDetailed(entry.Name, snippetDetail(entry), hitSnippetSendList.At(index))
		last := &palette.entries[len(palette.entries)-1]
		last.setCommand(entry.Command)
		last.recencyHint = entry.Name + "\n" + entry.Command
		last.searchOnly = folded
		last.depth = depth
	}
	header := func(label, key string, count int, depth uint8) {
		palette.addHeader(label, strconv.Itoa(count))
		last := &palette.entries[len(palette.entries)-1]
		last.foldKey, last.expanded, last.depth = key, palette.groupExpanded(key), depth
		folded = !last.expanded
	}
	if len(form.groups) == 0 {
		for index := range form.list {
			add(index, 0)
		}
	} else {
		// With groups, the unfiltered list is a collapsible tree in pre-order,
		// the ungrouped last; a search drops the headings and still matches
		// every snippet and its full group path.
		children := make(map[string][]string)
		for _, group := range form.groups {
			parent := strings.ToLower(snippetGroupParent(group))
			children[parent] = append(children[parent], group)
		}
		var visit func(string)
		visit = func(parent string) {
			for _, group := range children[strings.ToLower(parent)] {
				count := groupCount(group)
				key, depth := strings.ToLower(group), snippetGroupDepth(group)
				if palette.groupAncestorsExpanded(group) {
					header(snippetGroupLeaf(group), key, count, depth)
				}
				visit(group)
				folded = !palette.groupAncestorsExpanded(group) || !palette.groupExpanded(key)
				for index := range form.list {
					if sameSnippetGroup(form.list[index].Group, group) {
						add(index, depth+1)
					}
				}
			}
		}
		visit("")
		if form.hasUngrouped {
			count := 0
			for index := range form.list {
				if visible[index] && form.list[index].Group == "" {
					count++
				}
			}
			if count > 0 {
				header(state.messages.Tools.SnippetFilterNone, ungroupedFoldKey, count, 0)
				for index := range form.list {
					if form.list[index].Group == "" {
						add(index, 1)
					}
				}
			}
		}
	}
	if visibleCount == 0 {
		// Adding one means the Paths & Commands page now; the old page is retired.
		palette.add(state.messages.Tools.SnippetPickerAdd, hitPathCommands)
	}
	palette.rawQuery = ""
	palette.query = ""
	palette.filtered = false
	state.refreshCommandPalette()
}
