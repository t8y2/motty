package workbench

import (
	"strings"

	"github.com/vivaui/viva/ui"
)

// A saved host starts in one subtree. Subsequent checkbox choices belong
// to this terminal only. More specific choices win, including when a child
// is shown without the commands filed directly in its parent.
type terminalCommandFilter struct {
	hostID, group string
	all           *bool
	overrides     map[string]bool
}

func (f *terminalCommandFilter) visible(group string) bool {
	if len(f.overrides) > 0 {
		for key := commandGroupKey(group); ; key = snippetGroupParent(key) {
			if v, ok := f.overrides[key]; ok {
				return v
			}
			if snippetGroupParent(key) == "" {
				break
			}
		}
	}
	if f.all != nil {
		return *f.all
	}
	return snippetGroupWithin(group, f.group)
}

func (f *terminalCommandFilter) set(group string, visible bool) {
	key := commandGroupKey(group)
	if f.overrides == nil {
		f.overrides = make(map[string]bool)
	}
	for path := range f.overrides {
		if snippetGroupWithin(path, key) {
			delete(f.overrides, path)
		}
	}
	f.overrides[key] = visible
}

func (state *State) commandHostID() string {
	s, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || s.term == nil {
		return ""
	}
	id := s.savedCatalogID()
	if _, ok := state.hostByCatalogID(id); !ok {
		return ""
	}
	return id
}

func (state *State) activeCommandFilter() *terminalCommandFilter {
	if len(state.commands.hostGroups) == 0 {
		return nil
	}
	s, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || s.term == nil {
		return nil
	}
	id := s.savedCatalogID()
	group := state.commands.hostGroups[id]
	if _, ok := state.hostByCatalogID(id); group == "" || !ok {
		return nil
	}
	f := &s.term.commandFilter
	if f.hostID != id || f.group != group {
		*f = terminalCommandFilter{hostID: id, group: group}
	}
	return f
}

// Implicit folders disappear when their last command moves away. Never
// leave a host looking at a folder that the picker can no longer offer.
func (state *State) reconcileCommandHostGroups() {
	if len(state.commands.hostGroups) == 0 {
		return
	}
	groups := make(map[string]string, len(state.snippets.groups))
	for _, group := range state.snippets.groups {
		groups[strings.ToLower(group)] = group
	}
	for id, path := range state.commands.hostGroups {
		if name, ok := groups[strings.ToLower(path)]; ok {
			state.commands.hostGroups[id] = name
		} else {
			delete(state.commands.hostGroups, id)
		}
	}
}

func (state *State) declareCommandHostGroups(menu *ui.MenuItems, id string, groups []string) {
	current := state.commands.hostGroups[id]
	choose := func(label, group string) {
		if menu.Item(label).Chosen(sameSnippetGroup(group, current)).Clicked() {
			ui.After(func() { state.setCommandHostGroup(id, group) })
		}
	}
	choose(state.messages.Tools.CommandsGlobal, "")
	menu.Separator()
	for _, group := range groups {
		choose(state.snippetMoveGroupLabel(group), group)
	}
}

func (state *State) setCommandHostGroup(id, group string) {
	if id == "" || id != state.commandHostID() || state.modal != modalNone {
		return
	}
	if group != "" && !state.hasCommandGroup(group) {
		state.showActionWarning(state.messages.Tools.CommandsHostGroup, state.messages.Tools.SnippetGroupMissing)
		return
	}
	if state.commands.hostGroups == nil {
		state.commands.hostGroups = make(map[string]string)
	}
	prev := state.commands.hostGroups[id]
	if group == "" {
		delete(state.commands.hostGroups, id)
	} else {
		state.commands.hostGroups[id] = group
	}
	if err := state.saveWithResult(); err != nil {
		if prev == "" {
			delete(state.commands.hostGroups, id)
		} else {
			state.commands.hostGroups[id] = prev
		}
		state.reportSnippetSaveFailure(err)
		return
	}
	for i := range state.sessions {
		s := &state.sessions[i]
		if s.term != nil && s.savedCatalogID() == id && (prev != group || s.ID == state.activeSessionID) {
			s.term.commandFilter = terminalCommandFilter{}
		}
	}
	state.commands.offset = 0
	state.returnKeyboardToTerminal()
}

func (state *State) hasCommandGroup(path string) bool {
	for _, group := range state.snippets.groups {
		if sameSnippetGroup(group, path) {
			return true
		}
	}
	return false
}
