package workbench

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/text/pinyin"
)

// connectPickerHits is the place of the controls this file paints.
var connectPickerHits = tree.Feature("connect-picker")

// The new-tab picker is the command palette's list showing where a tab can
// connect: this computer, then every saved host under the group it is filed in.
// Choosing one creates the tab; closing it creates nothing.
var (
	hitConnectPickLocal = tree.ID(connectPickerHits, "connect-pick-local")
	hitConnectPickList  = tree.Sub(connectPickerHits, tree.Name("connect-pick")) // + the host's ID
	// hitConnectPickShellPicker expands the list of shells this computer can run.
	hitConnectPickShellPicker = tree.ID(connectPickerHits, "connect-pick-shell-picker")
	// hitConnectPickShells is a local terminal running one particular shell, by
	// its place among the shells this computer lists.
	hitConnectPickShells = tree.Sub(connectPickerHits, tree.Name("connect-pick-shell"))
	// hitConnectPickEdit is the pencil of a host row, by the host's ID too: it
	// opens the host's edit dialog instead of connecting.
	hitConnectPickEdit = tree.Sub(connectPickerHits, tree.Name("connect-pick-edit"))
	// hitConnectPickLocalElevated and hitConnectPickShellElevated are the shield
	// of the Local Terminal row and of a shell under it: the same choice with
	// administrator rights (see elevated.go).
	hitConnectPickLocalElevated = tree.ID(connectPickerHits, "connect-pick-local-elevated")
	hitConnectPickShellElevated = tree.Sub(connectPickerHits, tree.Name("connect-pick-shell-elevated"))
	hitConnectPickWorkspaceNew  = tree.ID(connectPickerHits, "workspace-new")
	hitConnectPickWorkspaces    = tree.Sub(connectPickerHits, tree.Name("workspace-template"))
	// hitConnectPickAdd opens the New Host dialog directly from the new-tab picker.
	hitConnectPickAdd = tree.ID(connectPickerHits, "connect-pick-add")
)

// connectPickerAddHostVisible reports whether the new-tab picker shows the
// quick "+ Add Host" button beside its search field.
func (state *State) connectPickerAddHostVisible() bool {
	palette := &state.commandPalette
	return palette.connect && !palette.workspaces && !palette.switching() && !state.terminalOnly
}

// openHostDialogFromConnectPicker opens the New Host dialog from the new-tab
// picker without closing the picker state so saving or cancelling returns to
// the refreshed picker via restoreAfterHostDialog. When the search field holds
// a recognizable connection target, its endpoint fields are prefilled.
func (state *State) openHostDialogFromConnectPicker() {
	typed := strings.TrimSpace(state.commandPalette.search.String())
	if typed != "" {
		if parsed, err := parseConnection(typed); err == nil && looksLikeConnectionTarget(typed, parsed) {
			state.openHostDialog()
			state.prefillHostDialogFromConnection(parsed)
			return
		}
	}
	state.openNewHostDialog()
}

func (state *State) newTab() {
	if !state.terminalOnly {
		if host, ok := state.hostByCatalogID(state.newTabHostID); ok {
			previous := state.activeSessionID
			state.clickConnectPick(hitConnectPickList.At(int(host.ID)))
			if state.activeSessionID != previous && state.modal == modalNone && state.terminalPage() && state.pendingFocus.IsZero() {
				state.returnKeyboardToTerminal()
			}
			return
		}
		if localShellSettingVisible() {
			state.refreshLocalShells()
		}
		if len(state.hosts) > 0 || localShellSettingVisible() && state.visibleShellCount() > 1 {
			state.showConnectPicker(0)
			return
		}
	}
	state.clickConnectPick(hitConnectPickLocal)
	state.pendingFocus = state.activeTerminalFocusHit()
}

// A secondary press always offers a choice, even with a default host.
func (state *State) newTabSecondaryPress(canvas *gfx.Canvas, id gfx.ID) {
	if state.terminalOnly {
		state.openLocalShellPickerOn(canvas, id, false)
		return
	}
	if event, ok := canvas.PointerOn(id); ok && event.Kind == gfx.PointerDown && event.Button == gfx.PointerButtonSecondary {
		state.openConnectPicker()
		canvas.Consume()
	}
}

func (state *State) openConnectPicker() {
	state.openConnectPickerFor(0)
}

// openConnectPickerFor opens the picker; a non-zero switchSession makes it
// choose what replaces that session (see switch_connection.go) instead of
// what a new tab connects to.
func (state *State) openConnectPickerFor(switchSession uint32) {
	if localShellSettingVisible() {
		state.refreshLocalShells()
	}
	state.showConnectPicker(switchSession)
}

func (state *State) showConnectPicker(switchSession uint32) {
	state.commandPalette.connect, state.commandPalette.snippets = true, false
	state.commandPalette.workspaces, state.commandPalette.switchSession = false, switchSession
	// The shells list opens the way the user left it: expanding it is a choice
	// that outlives one opening of the picker.
	state.commandPalette.localShells = state.localShellsExpanded
	state.modal = modalCommandPalette
	state.commandPalette.search = text.Editor{}
	if switchSession == 0 {
		state.restoreConnectPickerQuery()
	}
	state.commandPalette.filtered = false
	state.rebuildCommandPalette()
	if switchSession == 0 {
		state.restoreConnectPickerSelection()
	}
}

func (state *State) rememberConnectPicker() {
	palette := &state.commandPalette
	if !palette.connect || palette.snippets || palette.workspaces || palette.switchSession != 0 {
		return
	}
	palette.connectLastQuery = ""
	palette.connectLastTarget = gfx.ID{}
	query := strings.TrimSpace(palette.search.String())
	// The search field also accepts launch links, including one-time credentials.
	// Never restore such a link as an editable or actionable search.
	parsed, _ := parseConnection(query)
	normalized := strings.Join(strings.Fields(query), " ")
	if parsed.password != "" || parsed.alternateShell != "" || parsed.interactiveOnly ||
		redactLaunchText(normalized) != normalized {
		return
	}
	palette.connectLastQuery = query
	if palette.selected < 0 || palette.selected >= len(palette.visible) {
		return
	}
	entry := &palette.entries[palette.visible[palette.selected]]
	if (!entry.header || entry.folds()) && !entry.target.IsZero() {
		palette.connectLastTarget = entry.target
	}
}

func (state *State) restoreConnectPickerQuery() {
	if query := state.commandPalette.connectLastQuery; query != "" {
		state.commandPalette.search.Insert(query)
		// Keep the remembered search, but leave it selected so typing replaces
		// it and Backspace clears it without selecting by hand first (#4388).
		state.commandPalette.search.SetSelection(text.Range{Start: 0, End: state.commandPalette.search.RuneCount()})
	}
}

func (state *State) restoreConnectPickerSelection() {
	target := state.commandPalette.connectLastTarget
	if target.IsZero() {
		return
	}
	state.refreshCommandPalette()
	palette := &state.commandPalette
	for row, index := range palette.visible {
		if palette.entries[index].target == target {
			palette.selected = row
			palette.follow()
			return
		}
	}
}

// setLocalShellsExpanded opens or folds the shells under the picker's Local
// Terminal row and keeps that choice for the next opening, as the sort switch
// keeps its own. The caller rebuilds the list, since only it knows where the
// keyboard belongs after the rows change.
func (state *State) setLocalShellsExpanded(expanded bool) {
	state.commandPalette.localShells = expanded
	state.localShellsExpanded = expanded
	state.save()
}

// connectPickerTreeGroupKey names a tree group in the picker's fold state. The
// unnamed bucket has no path of its own, so it gets a key no folder can spell.
const connectPickerUngroupedGroupKey = "\x00connect-picker-ungrouped"

func connectPickerTreeGroupKey(name string) string {
	if name == "" {
		return connectPickerUngroupedGroupKey
	}
	return name
}

// connectGroupExpanded says whether the new-tab picker shows what is inside a
// host group. A group stays closed until the user opens it in the picker.
func (palette *commandPalette) connectGroupExpanded(key string) bool {
	return palette.connectExpanded[key]
}

// foldConnectGroup opens or closes one group of the new-tab picker's tree and
// keeps the list where it was, with the group's row still selected.
func (state *State) foldConnectGroup(key string, expand bool) {
	palette := &state.commandPalette
	if palette.connectGroupExpanded(key) == expand {
		return
	}
	if expand {
		if palette.connectExpanded == nil {
			palette.connectExpanded = make(map[string]bool)
		}
		palette.connectExpanded[key] = true
	} else {
		delete(palette.connectExpanded, key)
	}
	state.save()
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

func (state *State) rebuildConnectPicker() {
	palette := &state.commandPalette
	if palette.workspaces {
		palette.add(state.messages.WorkspaceNew, hitConnectPickWorkspaceNew)
		for index, template := range state.templates {
			palette.addDetailed(template.Name, fmt.Sprintf(state.messages.WorkspaceTemplateHostCountFmt, len(template.HostIDs)), hitConnectPickWorkspaces.At(index))
		}
		palette.rawQuery, palette.query, palette.filtered = "", "", false
		state.refreshCommandPalette()
		return
	}
	if state.recentConnectSort {
		palette.filtered = false
		state.refreshCommandPalette()
		return
	}
	state.eachConnectPickerLocalCandidate(func(item connectPickerCandidate) {
		palette.entries = append(palette.entries, item.entry())
	})
	palette.entries = state.appendConnectPickerTree(palette.entries)
	palette.rawQuery = ""
	palette.query = ""
	palette.filtered = false
	state.refreshCommandPalette()
}

// connectPickerGroupLabel names a tree row by the folder it is: its own leaf,
// not the whole path, since the tree's indentation already shows the path.
func (state *State) connectPickerGroupLabel(group hostGroup) string {
	if group.Name == "" {
		return state.messages.HostGroupDefault
	}
	if group.Label != "" {
		return group.Label
	}
	return hostGroupLeaf(group.Name)
}

// appendConnectPickerTree appends the saved hosts as a collapsible directory
// tree, with the unnamed bucket and top-level folders at the root. The list is
// in pre-order; rows inside a closed group stay in entries for the search but
// are marked so the unfiltered list leaves them out.
func (state *State) appendConnectPickerTree(entries []commandPaletteEntry) []commandPaletteEntry {
	palette := &state.commandPalette
	addHost := func(host Host, group *hostGroup, depth uint8, folded bool) {
		entry := state.connectPickerHostCandidate(host, group).entry()
		if group != nil {
			entry.hostGroup = state.hostGroupLabel(*group)
		}
		entry.depth = depth
		entry.groupFolded = folded
		entries = append(entries, entry)
	}
	if state.namedHostGroups() == 0 {
		for _, host := range state.hosts {
			if state.connectPickerOffersHost(host) {
				addHost(host, nil, 0, false)
			}
		}
		return entries
	}
	hostsByGroup := make(map[string][]int)
	for index, host := range state.hosts {
		if !state.connectPickerOffersHost(host) {
			continue
		}
		path := strings.TrimSpace(host.Group)
		hostsByGroup[path] = append(hostsByGroup[path], index)
	}
	var roots []int
	children := make(map[string][]int)
	for index, group := range state.hostGroups {
		if group.Name == "" {
			if len(hostsByGroup[""]) > 0 {
				roots = append(roots, index)
			}
			continue
		}
		if parent := hostGroupParent(group.Name); parent != "" {
			children[parent] = append(children[parent], index)
		} else {
			roots = append(roots, index)
		}
	}
	// The switch picker leaves out a folder with nothing in it to switch to,
	// as it leaves out the hosts that made it a folder.
	var offersHosts func(name string) bool
	offersHosts = func(name string) bool {
		if len(hostsByGroup[name]) > 0 {
			return true
		}
		for _, child := range children[name] {
			if offersHosts(state.hostGroups[child].Name) {
				return true
			}
		}
		return false
	}
	var appendGroup func(groupIndex int, depth uint8, ancestorFolded bool)
	appendGroup = func(groupIndex int, depth uint8, ancestorFolded bool) {
		group := &state.hostGroups[groupIndex]
		if palette.switching() && !offersHosts(group.Name) {
			return
		}
		key := connectPickerTreeGroupKey(group.Name)
		expanded := palette.connectGroupExpanded(key)
		folded := ancestorFolded || !expanded
		if !ancestorFolded {
			// A group's count is every host filed in it; the switch picker
			// leaves some out, so it shows none, as the recent list does.
			count := group.Count
			if palette.switching() {
				count = ""
			}
			entries = append(entries, commandPaletteEntry{
				label: state.connectPickerGroupLabel(*group), detail: count,
				header: true, foldKey: key, expanded: expanded, depth: depth,
			})
		}
		for _, hostIndex := range hostsByGroup[group.Name] {
			addHost(state.hosts[hostIndex], group, depth+1, folded)
		}
		for _, childIndex := range children[group.Name] {
			appendGroup(childIndex, depth+1, folded)
		}
	}
	for _, root := range roots {
		appendGroup(root, 0, false)
	}
	return entries
}

// connectPickerCandidate is a selectable row in default order; group is nil
// for local terminals and for hosts when the catalog has no named groups.
type connectPickerCandidate struct {
	label, detail string
	hostHint      string
	hostColor     string
	target        gfx.ID
	group         *hostGroup
	key           string
	// searchOnly rows are indexed for the search but stay out of the
	// unfiltered list until the Local Terminal row is expanded.
	searchOnly bool
}

func (item connectPickerCandidate) entry() commandPaletteEntry {
	return commandPaletteEntry{
		label: item.label, detail: item.detail, search: strings.ToLower(item.label + " " + item.detail),
		target: item.target, searchOnly: item.searchOnly, hostHint: item.hostHint, hostColor: item.hostColor,
	}
}

// eachConnectPickerLocalCandidate keeps the Local Terminal row and the shells
// behind it together for both views of the picker.
func (state *State) eachConnectPickerLocalCandidate(add func(connectPickerCandidate)) {
	local := localHost(state.messages.LocalTerminalTitle)
	add(connectPickerCandidate{label: state.messages.LocalTerminal, detail: local.Address, target: hitConnectPickLocal, key: "local-terminal"})
	if choices := state.localShellMenu.choices; localShellSettingVisible() && state.visibleShellCount() > 1 {
		for index, choice := range choices {
			if state.shellHidden(choice) {
				continue
			}
			add(connectPickerCandidate{label: state.messages.LocalTerminal + " (" + choice.Name + ")", detail: local.Address, target: hitConnectPickShells.At(index), key: "local-terminal", searchOnly: true})
		}
	}
}

// connectPickerOffersHost reports whether the picker lists host: every host
// for a new tab, and only one that can take a pane's place when switching.
func (state *State) connectPickerOffersHost(host Host) bool {
	if !state.commandPalette.switching() {
		return true
	}
	return state.switchOffersHost(host)
}

func (state *State) connectPickerHostCandidate(host Host, group *hostGroup) connectPickerCandidate {
	return connectPickerCandidate{
		label: host.Label, detail: state.sessionAddress(host), target: hitConnectPickList.At(int(host.ID)),
		group: group, key: host.CatalogID, hostColor: host.Color,
		hostHint: hostTagsAndNotesTooltip(state.messages.FieldTags, strings.TrimSpace(host.Tags), state.hostNotesTooltip(host)),
	}
}

// eachConnectPickerCandidate keeps both modes' labels, targets and default
// ordering together. Each mode decides how to filter, sort and head its rows.
func (state *State) eachConnectPickerCandidate(add func(connectPickerCandidate)) {
	state.eachConnectPickerLocalCandidate(add)
	addHost := func(host Host, group *hostGroup) {
		if !state.connectPickerOffersHost(host) {
			return
		}
		add(state.connectPickerHostCandidate(host, group))
	}
	if state.namedHostGroups() == 0 {
		for _, host := range state.hosts {
			addHost(host, nil)
		}
		return
	}
	for index := range state.hostGroups {
		group := &state.hostGroups[index]
		for _, host := range state.hosts {
			if strings.TrimSpace(host.Group) == group.Name {
				addHost(host, group)
			}
		}
	}
}

// matchesConnectWords reports whether every keyword of the picker's search is
// in the row's text or spells its name in pinyin, so "bj" and "beijing" both
// find 北京. Addresses and group names are searched as text only.
func matchesConnectWords(search, label string, keywords []string) bool {
	return matchesConnectWordsMode(search, label, keywords, false)
}

// matchesConnectWordsMode matches every keyword as a literal substring, and
// when exact is false also allows pinyin matches against label (stripping IME
// syllable separators such as ' in "t'y").
func matchesConnectWordsMode(search, label string, keywords []string, exact bool) bool {
	for _, keyword := range keywords {
		if !strings.Contains(search, keyword) && (exact || !pinyin.Match(label, normalizePinyinQuery(keyword))) {
			return false
		}
	}
	return true
}

// refreshOpenHostPalette updates both the new-tab picker and the command
// palette's Connect commands. Filtering alone reuses the old entries.
func (state *State) refreshOpenHostPalette() {
	palette := &state.commandPalette
	if state.modal != modalCommandPalette || palette.workspaces || palette.snippets {
		return
	}
	if !palette.connect && state.terminalOnly {
		return
	}
	// A new host can sort ahead of the row Enter would connect to.
	var selected commandPaletteEntry
	if row := palette.selected; row >= 0 && row < len(palette.visible) {
		selected = palette.entries[palette.visible[row]]
	}
	scroll := palette.scroll
	state.rebuildCommandPalette()
	for row, index := range palette.visible {
		entry := &palette.entries[index]
		if !selected.target.IsZero() && entry.target == selected.target ||
			selected.foldKey != "" && entry.foldKey == selected.foldKey ||
			selected.quickConnect != nil && entry.quickConnect != nil && entry.quickConnect.protocol == selected.quickConnect.protocol {
			palette.selected, palette.scroll = row, scroll
			break
		}
	}
	// Enter acts on this row. Reveal it even if it moved past the viewport
	// or the previous target disappeared and the first choice took its place.
	palette.follow()
}

func connectPickerRowControl(id gfx.ID) bool {
	return id.Scope() == hitConnectPickEdit || id == hitConnectPickShellPicker ||
		id == hitConnectPickLocalElevated || id.Scope() == hitConnectPickShellElevated
}

// connectPickEdit is the pencil of a host row, named by the host: zero for the
// rows that are not a saved host.
func connectPickEdit(target gfx.ID) gfx.ID {
	if target.Scope() != hitConnectPickList {
		return gfx.ID{}
	}
	return hitConnectPickEdit.At(item(target))
}

// connectPickElevated is the shield of a row that starts a local shell: zero for
// the rows that do not.
func (state *State) connectPickElevated(target gfx.ID) gfx.ID {
	switch {
	case target == hitConnectPickLocal:
		return hitConnectPickLocalElevated
	case target.Scope() == hitConnectPickShells:
		if index := item(target); index >= 0 && index < len(state.localShellMenu.choices) && state.isCustomShellChoice(state.localShellMenu.choices[index]) {
			return gfx.ID{}
		}
		return hitConnectPickShellElevated.At(item(target))
	}
	return gfx.ID{}
}

// connectPickShell is the shell a picker row or its shield stands for, and
// whether it stands for one at all. The Local Terminal row is the default shell,
// which is the empty path.
func (state *State) connectPickShell(id gfx.ID) (path string, ok bool) {
	switch {
	case id == hitConnectPickLocal, id == hitConnectPickLocalElevated:
		return "", true
	case id.Scope() == hitConnectPickShells, id.Scope() == hitConnectPickShellElevated:
		choices := state.localShellMenu.choices
		if index := item(id); index >= 0 && index < len(choices) {
			return choices[index].Path, true
		}
	}
	return "", false
}

// startElevatedFromPicker closes the picker and asks for the elevated copy, as
// choosing a row closes it and opens the tab.
func (state *State) startElevatedFromPicker(id gfx.ID) bool {
	shell, ok := state.connectPickShell(id)
	if !ok || !state.canStartElevated() || state.commandPalette.switching() {
		return false
	}
	if _, custom := state.localCustomShellFor(shell); custom {
		return false
	}
	state.closeCommandPalette()
	state.startElevatedTerminal(shell)
	return true
}

// clickConnectPick connects the picker's choice in a tab of its own.
func (state *State) clickConnectPick(id gfx.ID) bool {
	switch {
	case id == hitConnectPickWorkspaceNew:
		state.openWorkspaceDraft(workspaceDraftTemporary)
	case id.Scope() == hitConnectPickWorkspaces:
		index, ok := id.In(hitConnectPickWorkspaces)
		if !ok || index >= len(state.templates) {
			return true
		}
		state.selectedWorkspaceTemplateID = state.templates[index].ID
		state.applySelectedWorkspaceTemplate()
	case id == hitConnectPickLocal:
		state.pendingWorkspace, state.pendingPane = 0, 0
		state.openLocalTerminal()
	case id.Scope() == hitConnectPickShells:
		choices := state.localShellMenu.choices
		if index := item(id); index < len(choices) {
			state.pendingWorkspace, state.pendingPane = 0, 0
			state.openLocalTerminalWith(choices[index])
		}
	case id.Scope() == hitConnectPickList:
		host, ok := state.hostByID(uint32(item(id)))
		if !ok {
			return true
		}
		state.pendingWorkspace, state.pendingPane = 0, 0
		state.newHostSession(host)
	default:
		return false
	}
	return true
}

// appendConnectPickerQuickEntries appends quick-connect candidates to the end
// of the connect picker list, reusing palette.fallback so the next refresh
// drops them before filtering.
func (state *State) appendConnectPickerQuickEntries(rawQuery string) {
	palette := &state.commandPalette
	entries := state.connectPickerQuickEntries(rawQuery)
	if len(entries) == 0 {
		return
	}
	palette.fallback = len(palette.entries)
	palette.fallbackShown = true
	for _, entry := range entries {
		palette.entries = append(palette.entries, entry)
		palette.visible = append(palette.visible, len(palette.entries)-1)
	}
}

// connectPickerQuickEntries builds quick-connect candidates for the new-tab
// connect picker:
//   - returns nil when existing matches are shown and the query does not look
//     like a network target (no ".", ":", "@", or explicit protocol);
//   - returns a single entry when the query names an explicit protocol;
//   - returns SSH, TELNET, RDP, and VNC entries for a bare address, promoting
//     the matching protocol first when its default port is given explicitly.
func (state *State) connectPickerQuickEntries(rawQuery string) []commandPaletteEntry {
	typed := strings.TrimSpace(rawQuery)
	if typed == "" {
		return nil
	}
	parsed, err := parseConnection(typed)
	if err != nil {
		return nil
	}
	if len(state.commandPalette.visible) > 0 && !looksLikeConnectionTarget(typed, parsed) {
		return nil
	}
	label := fmt.Sprintf(state.messages.NewTabQuickConnectFmt, redactLaunchText(typed))
	if parsed.explicitProtocol {
		conn := parsed
		conn.quickConnect = true
		detail := state.connectPickerQuickProtocolLabel(conn)
		return []commandPaletteEntry{{
			label:          label,
			accessibleName: label + " (" + detail + ")",
			detail:         detail,
			quickConnect:   &conn,
		}}
	}
	protocols := connectPickerQuickProtocols(parsed)
	entries := make([]commandPaletteEntry, 0, len(protocols))
	for _, proto := range protocols {
		conn := parsed
		conn.protocol = proto
		conn.explicitProtocol = true
		conn.quickConnect = true
		if !parsed.explicitPort {
			conn.port = Host{Protocol: proto}.defaultPort()
		}
		detail := state.connectPickerQuickProtocolLabel(conn)
		entries = append(entries, commandPaletteEntry{
			label:          label,
			accessibleName: label + " (" + detail + ")",
			detail:         detail,
			quickConnect:   &conn,
		})
	}
	return entries
}

// connectPickerQuickProtocols returns the protocol order for a bare address,
// placing a protocol first when the query explicitly specifies its default port.
func connectPickerQuickProtocols(parsed connection) []hostProtocol {
	if parsed.explicitPort {
		switch parsed.port {
		case defaultTelnetPort:
			return []hostProtocol{protocolTelnet, protocolSSH, protocolRDP, protocolVNC}
		case defaultRDPPort:
			return []hostProtocol{protocolRDP, protocolSSH, protocolTelnet, protocolVNC}
		case defaultVNCPort:
			return []hostProtocol{protocolVNC, protocolSSH, protocolTelnet, protocolRDP}
		}
	}
	return []hostProtocol{protocolSSH, protocolTelnet, protocolRDP, protocolVNC}
}

// connectPickerQuickProtocolLabel returns the protocol label shown on the
// right side of a quick-connect candidate row, using the same localized
// protocol names as the host form.
func (state *State) connectPickerQuickProtocolLabel(conn connection) string {
	label := state.hostProtocolChoiceLabel(conn.protocol)
	if conn.protocol == protocolSSH && conn.files {
		label = "SFTP"
	}
	if conn.viaSSH {
		return label + " + " + state.hostProtocolChoiceLabel(protocolSSH)
	}
	return label
}
