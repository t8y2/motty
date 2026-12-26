package workbench

import (
	"fmt"
	"slices"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"

	"motty/internal/i18n"
)

// The Host tags group of Settings manages the tags: the ones added there, the
// built-in suggestions and every tag the hosts use, so a tag is added, renamed
// or taken off every host at once instead of host by host. A tag added here,
// including the new name of a renamed suggestion, is suggested to every host
// form until it is deleted, whether or not a host has it. A built-in suggestion
// that is deleted or renamed away is remembered by its key, the same in every
// language, and stays out of the host form's list; its name can be added back
// as a tag of the user's own.

var hostTagSettingsHits = tree.Feature("host-tag-settings")

var (
	hitHostTagAddHits    = tree.ID(hostTagSettingsHits, "add")
	hitHostTagRenameList = tree.Sub(hostTagSettingsHits, tree.Name("rename")) // + tag index
	hitHostTagDeleteList = tree.Sub(hostTagSettingsHits, tree.Name("delete")) // + tag index
)

// builtinHostTag is a tag the host form suggests before any host has one.
type builtinHostTag struct {
	key                              string
	simplified, traditional, russian string
}

var builtinHostTags = [...]builtinHostTag{
	{key: "dev", simplified: "开发", traditional: "開發", russian: "Разработка"},
	{key: "test", simplified: "测试", traditional: "測試", russian: "Тестирование"},
	{key: "prod", simplified: "生产", traditional: "生產", russian: "Продакшен"},
}

func (tag builtinHostTag) name(language i18n.Language) string {
	switch language {
	case i18n.TraditionalChinese:
		return tag.traditional
	case i18n.Russian:
		return tag.russian
	}
	return tag.simplified
}

// normalizeHiddenHostTags keeps the known built-in keys, once each, in their
// own order, so a saved list from another build reads the same everywhere.
func normalizeHiddenHostTags(keys []string) []string {
	var kept []string
	for _, tag := range builtinHostTags {
		if slices.Contains(keys, tag.key) {
			kept = append(kept, tag.key)
		}
	}
	return kept
}

// normalizeCustomHostTags keeps the names that are a tag, once each ignoring
// case as the inventory does, in the order given.
func normalizeCustomHostTags(names []string) []string {
	var kept []string
	for _, name := range names {
		name = strings.TrimSpace(name)
		if !validHostTag(name) || slices.ContainsFunc(kept, func(kept string) bool { return strings.EqualFold(kept, name) }) {
			continue
		}
		kept = append(kept, name)
	}
	return kept
}

// hostTagEntry is one tag of the inventory: its name as shown, how many hosts
// carry it, the key of the built-in suggestion it is, if it is one, and
// whether the user added it in Settings.
type hostTagEntry struct {
	name    string
	hosts   int
	builtin string
	custom  bool
}

// hostTagInventory lists the built-in suggestions still offered, then the tags
// added in Settings, then every other tag in the order the hosts first use it.
// Tags differing only in case are one tag, as they are in the host form.
func (state *State) hostTagInventory() []hostTagEntry {
	var entries []hostTagEntry
	find := func(name string) int {
		return slices.IndexFunc(entries, func(entry hostTagEntry) bool { return strings.EqualFold(entry.name, name) })
	}
	for _, tag := range builtinHostTags {
		if !slices.Contains(state.hiddenHostTags, tag.key) {
			entries = append(entries, hostTagEntry{name: tag.name(state.language), builtin: tag.key})
		}
	}
	for _, name := range state.customHostTags {
		if find(name) < 0 {
			entries = append(entries, hostTagEntry{name: name, custom: true})
		}
	}
	for _, host := range state.hosts {
		tags, _ := parseHostTags(host.Tags)
		for _, tag := range tags {
			if index := find(tag); index >= 0 {
				entries[index].hosts++
				continue
			}
			entries = append(entries, hostTagEntry{name: tag, hosts: 1, builtin: state.builtinHostTagKey(tag)})
		}
	}
	return entries
}

// builtinHostTagKey is the key of the built-in suggestion named name in this
// language, or "".
func (state *State) builtinHostTagKey(name string) string {
	for _, tag := range builtinHostTags {
		if strings.EqualFold(tag.name(state.language), name) {
			return tag.key
		}
	}
	return ""
}

// hideBuiltinHostTag stops suggesting the built-in tag with that key.
func (state *State) hideBuiltinHostTag(key string) {
	if key != "" && !slices.Contains(state.hiddenHostTags, key) {
		state.hiddenHostTags = normalizeHiddenHostTags(append(state.hiddenHostTags, key))
	}
}

// retagHosts gives every host carrying the tag name the tag to instead, or takes
// it off when to is empty, and reports how many hosts changed. A host that
// already has to keeps one of it.
func (state *State) retagHosts(name, to string) int {
	count := 0
	for index := range state.hosts {
		host := &state.hosts[index]
		tags, _ := parseHostTags(host.Tags)
		at := slices.IndexFunc(tags, func(tag string) bool { return strings.EqualFold(tag, name) })
		if at < 0 {
			continue
		}
		if to == "" {
			tags = slices.Delete(tags, at, at+1)
		} else {
			tags[at] = to
		}
		if normalized, ok := normalizeHostTags(tags); ok {
			tags = normalized
		}
		setHostTags(host, tags)
		count++
	}
	return count
}

// addHostTag adds the tag to the host form's suggestions. It returns the text
// of an error to show in the form, or "" when it is done.
func (state *State) addHostTag(name string) string {
	m := state.messages.HostTags
	name = strings.TrimSpace(name)
	if !validHostTag(name) {
		return state.messages.ErrHostTagsInvalid
	}
	if slices.ContainsFunc(state.hostTagInventory(), func(entry hostTagEntry) bool { return strings.EqualFold(entry.name, name) }) {
		return m.ErrExists
	}
	state.customHostTags = append(state.customHostTags, name)
	state.status = fmt.Sprintf(m.StatusAddedFmt, name)
	state.save()
	return ""
}

// renameHostTag renames the tag on every host. A suggestion (a built-in one or
// one added in Settings) stays a suggestion under its new name, so it is not
// lost once no host has it. It returns the text of an error to show in the
// form, or "" when it is done.
func (state *State) renameHostTag(name, to string) string {
	to = strings.TrimSpace(to)
	if !validHostTag(to) {
		return state.messages.ErrHostTagsInvalid
	}
	if to == name {
		return ""
	}
	count := state.retagHosts(name, to)
	if strings.EqualFold(state.hostSearchTag, name) {
		state.hostSearchTag = to
	}
	// The suggestion now has another name: offering the old one beside it
	// would bring back what was just renamed away.
	key := state.builtinHostTagKey(name)
	state.hideBuiltinHostTag(key)
	if key != "" || slices.ContainsFunc(state.customHostTags, func(tag string) bool { return strings.EqualFold(tag, name) }) {
		state.renameCustomHostTag(name, to)
	}
	if count > 0 {
		state.hostDataChanged()
	}
	state.status = fmt.Sprintf(state.messages.HostTags.StatusRenamedFmt, to, count)
	state.save()
	return ""
}

// renameCustomHostTag gives the custom tag named from the name to, adding to
// when from is a built-in suggestion; a name another custom tag has merges
// the two, keeping the spelling already listed.
func (state *State) renameCustomHostTag(from, to string) {
	same := func(tag, name string) bool { return strings.EqualFold(tag, name) }
	at := slices.IndexFunc(state.customHostTags, func(tag string) bool { return same(tag, from) })
	if slices.ContainsFunc(state.customHostTags, func(tag string) bool { return same(tag, to) }) {
		if at >= 0 {
			state.customHostTags = slices.Delete(state.customHostTags, at, at+1)
		}
		return
	}
	if at >= 0 {
		state.customHostTags[at] = to
		return
	}
	state.customHostTags = append(state.customHostTags, to)
}

// deleteHostTag takes the tag off every host and stops suggesting it.
func (state *State) deleteHostTag(name string) {
	count := state.retagHosts(name, "")
	state.hideBuiltinHostTag(state.builtinHostTagKey(name))
	state.customHostTags = slices.DeleteFunc(state.customHostTags, func(tag string) bool { return strings.EqualFold(tag, name) })
	if count > 0 {
		state.hostDataChanged()
	}
	state.status = fmt.Sprintf(state.messages.HostTags.StatusDeletedFmt, name)
	state.save()
}

func (state *State) openAddHostTagForm() {
	m := state.messages.HostTags
	state.openForm(formDialog{
		title: m.AddTitle, submit: m.Save,
		run: func(state *State, form *formDialog) string {
			return state.addHostTag(form.value(0))
		},
	}, formField{label: m.NameLabel})
}

func (state *State) openRenameHostTagForm(name string) {
	m := state.messages.HostTags
	form := state.openForm(formDialog{
		title: m.RenameTitle, description: fmt.Sprintf(m.RenameFmt, name), submit: m.Save,
		run: func(state *State, form *formDialog) string {
			return state.renameHostTag(name, form.value(0))
		},
	}, formField{label: m.NameLabel, placeholder: name})
	form.set(0, name)
}

func (state *State) askDeleteHostTag(entry hostTagEntry) {
	state.ruleDelete = ruleDelete{kind: ruleDeleteHostTag, name: entry.name, uses: entry.hosts}
	state.modal = modalDeleteRule
}

// clickHostTagSettings handles the group's buttons. An index is looked up again
// in the inventory as it is now, so a press always acts on the row it was on.
func (state *State) clickHostTagSettings(id gfx.ID) bool {
	switch {
	case id == hitHostTagAddHits:
		state.openAddHostTagForm()
	case id.Scope() == hitHostTagRenameList, id.Scope() == hitHostTagDeleteList:
		entries := state.hostTagInventory()
		index := item(id)
		if index < 0 || index >= len(entries) {
			return true
		}
		if id.Scope() == hitHostTagRenameList {
			state.openRenameHostTagForm(entries[index].name)
		} else {
			state.askDeleteHostTag(entries[index])
		}
	default:
		return false
	}
	return true
}

// paintHostTagSettings is the page's row for the tags: how many there are, and
// Manage, which lists them in a dialog to rename, delete or add.
func (state *State) paintHostTagSettings(page *settingsPage) {
	m := state.messages.HostTags
	page.manageRow(m.Group, state.settingsManageSummary(len(state.hostTagInventory())), hitSettingsHostTagsManage)
}

// declareHostTagRows is the list the Manage dialog shows.
func (state *State) declareHostTagRows(page *settingsPage) {
	m := state.messages.HostTags
	entries := state.hostTagInventory()
	page.group("", func() {
		// The tags are the user's own names, not settings to find; a tag
		// named like a setting must not take that setting's search ring.
		page.unanchored = true
		for index, entry := range entries {
			uses := m.UsedByNone
			if entry.hosts > 0 {
				uses = fmt.Sprintf(m.UsedByFmt, entry.hosts)
			}
			if entry.builtin != "" {
				uses = m.BuiltIn + " (" + uses + ")"
			}
			page.actionRow(entry.name, uses, false,
				components.ButtonAction{ID: hitHostTagRenameList.At(index), Label: m.Rename, Variant: components.ButtonDefault},
				components.ButtonAction{ID: hitHostTagDeleteList.At(index), Label: m.Delete, Variant: components.ButtonDefault})
		}
		page.unanchored = false
		// The way to a tag no host has yet. With nothing listed, the row also
		// says so; the tags the hosts have are edited on the hosts.
		label := ""
		if len(entries) == 0 {
			label = m.Empty
		}
		// The search finds the row by its button when the row has no words.
		page.anchorAs = m.Add
		page.actionRow(label, "", false,
			components.ButtonAction{ID: hitHostTagAddHits, Label: m.Add, Variant: components.ButtonDefault})
		page.anchorAs = ""
	})
}

// anyHostTagged reports whether a host carries a tag, without parsing them.
func (state *State) anyHostTagged() bool {
	return slices.ContainsFunc(state.hosts, func(host Host) bool { return strings.TrimSpace(host.Tags) != "" })
}
