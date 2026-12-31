package workbench

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/text/pinyin"
	"github.com/vivaui/viva/ui"

	"motty/internal/fuzzy"
)

// commandPaletteHits is the place of the controls this file paints.
var commandPaletteHits = tree.Feature("command-palette")

var (
	// hitCommandPalette is the toolbar action that opens the palette.
	hitCommandPalette        = tree.ID(commandPaletteHits, "command-palette")
	hitCommandPaletteDismiss = tree.ID(commandPaletteHits, "command-palette-dismiss")
	hitCommandPaletteClose   = tree.ID(commandPaletteHits, "command-palette-close")
	hitCommandPaletteSearch  = tree.ID(commandPaletteHits, "command-palette-search")
	hitCommandPaletteSFTP    = tree.ID(commandPaletteHits, "command-palette-sftp")
	hitSnippetPickerAdd      = tree.ID(commandPaletteHits, "snippet-picker-add")
	hitCommandPaletteItems   = tree.Sub(commandPaletteHits, tree.Name("command-palette-items"))
	// The group headings of the new-tab picker are places too: the pointer over
	// one shows no choice lit, and a press on one chooses nothing.
	hitCommandPaletteHeaders = tree.Sub(commandPaletteHits, tree.Name("command-palette-group"))
)

type commandPaletteEntry struct {
	label          string
	accessibleName string // accessible name when the visible label alone is ambiguous
	primary        string // original-case primary name ranked ahead of prefixes, groups and commands
	recency        string
	recencyHint    string
	hostGroup      string // shown beside the name when a search hides the group headings
	hostHint       string // tags and notes, with the login time in recent order
	hostColor      string // saved host's color in the new-tab picker
	detail         string // shown after the label, muted (a host's address)
	command        string // snippet command text searched alongside label and detail
	// pinyin is the snippet name searched by its pinyin initials or syllables,
	// as the connect picker searches host names; empty for every other row.
	pinyin string
	search string
	target gfx.ID
	// searchOnly rows answer the search without appearing in the unfiltered
	// list. The shells behind the Local Terminal row use this: one line until
	// the user expands it, but typing "bash" still finds the shell.
	searchOnly bool
	// groupFolded rows are inside a closed host group of the new-tab picker's
	// tree. The search still finds them, but the unfiltered list leaves them
	// out even when the Local Terminal row's shells are expanded.
	groupFolded bool
	// header marks a group of the new-tab picker, not a choice in it. Putting
	// the cursor on one shows nothing selected, and the keyboard steps over it.
	header bool
	// foldKey makes a header a row that folds its group: a choice of its own,
	// which opens or closes the rows under it. foldKey names the group and
	// expanded says which way it is now. depth indents nested groups and their
	// rows in the unfiltered tree. Headers without foldKey only label.
	foldKey  string
	expanded bool
	depth    uint8
	// checkable rows are choices that tick on and off without closing the
	// palette: the terminals a command is sent to.
	checkable bool
	checked   bool
	// newHost marks the fallback row a typed target added: choosing it opens the
	// New Host form on that target instead of running a command.
	newHost bool
	// quickConnect marks a temporary connection candidate appended by the
	// connect picker, carrying the parsed destination and protocol.
	quickConnect *connection
}

// folds reports whether the entry is a header that opens and closes a group.
func (entry *commandPaletteEntry) folds() bool { return entry.header && entry.foldKey != "" }

// isLabel reports whether the entry only names a group: the pointer and the
// keyboard pass over it.
func (entry *commandPaletteEntry) isLabel() bool { return entry.header && !entry.folds() }

func (entry *commandPaletteEntry) primaryName() string {
	if entry.primary == "" {
		return entry.label
	}
	return entry.primary
}

type commandPalette struct {
	search   text.Editor
	rawQuery string
	query    string
	filtered bool
	// entries is everything the palette offers and visible the indexes of those
	// the search keeps. They are kept only while the palette is open: a list as
	// long as the saved snippets or hosts costs nothing once it is closed.
	entries []commandPaletteEntry
	visible []int
	matches []commandPaletteMatch
	// fallback is the place in entries of the New Host row the search added for
	// a typed target, and fallbackShown says it is there. The row is not one of
	// the list's own: the next search takes it back before filtering.
	fallback      int
	fallbackShown bool
	// selected is a logical row in visible; scroll is the pixel offset the
	// rows are shown at, and scrollState the page scroll area that holds it.
	selected    int
	scroll      float32
	scrollState *ui.ScrollState
	listRect    gfx.Rect
	// connect makes the list a picker of where a new tab connects, instead of
	// the palette of commands.
	connect    bool
	workspaces bool
	// switchSession is the session the connect picker chooses a replacement
	// for (see switch_connection.go); zero is the picker of a new tab.
	switchSession uint32
	// connectLastQuery and connectLastTarget remember the new-tab picker's
	// search and highlighted choice when it closes, so reopening it keeps the
	// user's place instead of making them search and choose again.
	connectLastQuery  string
	connectLastTarget gfx.ID
	// localShells expands the Local Terminal row into the shells this computer
	// can run, inside the same searchable new-tab list. It is opened from the
	// saved preference and written back through setLocalShellsExpanded.
	localShells bool
	// connectExpanded are the host groups the new-tab picker's tree shows open,
	// by fold key. The picker remembers its own folds across restarts,
	// independently of the hosts page.
	connectExpanded map[string]bool
	// snippets makes the list a picker of the saved snippets to send to the
	// active terminal, opened from the terminal toolbar.
	snippets bool
	// expandedGroups are the snippet groups the picker shows open, by fold key.
	// It starts empty, so every group begins closed and a search is what looks
	// inside them.
	expandedGroups []string
	snippetTree    snippetPickerTree
	treeMode       bool
	returnToPicker bool
	// ctx is the workbench page's declaration context of the last paint; body
	// declares the dialog into it, kept so a paint makes no closure.
	body func()
	// listOver records the viewport for scroll and keyboard navigation.
	listOver func(*ui.DrawContext)
	// sort is the switch's value, derived from workspaces and recentConnectSort
	// before every paint and written back by its choice.
	sort        connectSortChoice
	searchField ui.Field
	searchBound bool
	searchLabel string
	searchPlace string
	emptyText   string
	bodyWidth   float32
	// sortLeft, sortTop and sortHeight place the new-tab picker's
	// default/workspaces/recent switch in the dialog's title row, relative to
	// the dialog body the page declares.
	sortLeft, sortTop, sortHeight float32
}

func (state *State) openCommandPalette() {
	state.commandPalette.connect, state.commandPalette.snippets, state.commandPalette.workspaces, state.commandPalette.localShells = false, false, false, false
	state.commandPalette.switchSession = 0
	state.modal = modalCommandPalette
	state.commandPalette.search = text.Editor{}
	state.commandPalette.query = ""
	state.commandPalette.rawQuery = ""
	state.commandPalette.filtered = false
	state.rebuildCommandPalette()
}

func (state *State) closeCommandPalette() {
	state.rememberConnectPicker()
	state.commandPalette.snippetTree = snippetPickerTree{}
	state.commandPalette.returnToPicker = false
	if state.snippets.folderMenu.fromPicker {
		state.snippets.folderMenu.open = false
	}
	if state.snippetMenu.fromPicker {
		state.snippetMenu.open = false
	}
	state.commandPalette.connect, state.commandPalette.snippets, state.commandPalette.workspaces, state.commandPalette.localShells = false, false, false, false
	state.commandPalette.switchSession = 0
	state.modal = modalNone
	state.commandPalette.search = text.Editor{}
	state.commandPalette.query = ""
	state.commandPalette.rawQuery = ""
	state.commandPalette.filtered = false
	state.commandPalette.entries = nil
	state.commandPalette.visible = nil
	state.commandPalette.matches = nil
	state.commandPalette.fallbackShown = false
	state.commandPalette.selected = 0
	state.commandPalette.scroll = 0
}

// dismissCommandPalette closes the palette on cancellation and returns keyboard
// focus to the terminal when cancelling from a terminal page rather than
// leaving focus on the toolbar button that opened the picker.
func (state *State) dismissCommandPalette() {
	state.closeCommandPalette()
	if state.terminalPage() {
		state.returnKeyboardToTerminal()
	}
}

func (state *State) rebuildCommandPalette() {
	state.ensureWorkspaceDeck()
	palette := &state.commandPalette
	palette.dropFallback()
	palette.entries = palette.entries[:0]
	palette.selected, palette.scroll = 0, 0
	messages := state.messages
	if palette.connect {
		state.rebuildConnectPicker()
		return
	}
	if palette.snippets {
		state.rebuildSnippetPicker()
		return
	}
	// The sidebar's pages are the palette's navigation: the table that orders the
	// sidebar also names each page here, and each page's label is the one the
	// sidebar shows. A page added there is reachable from the palette without
	// being added a second time, which is how the monitor page went missing.
	// The terminal-only window lists none of the pages, and none of the host
	// and panel commands: only the terminal's own, and the way back.
	full := !state.terminalOnly
	if full {
		for _, page := range state.navPages() {
			palette.add(state.navPageLabel(page.page), page.id)
		}
	}
	if !state.elevated {
		palette.add(messages.NavSettings, hitSettings)
		if state.canSetBorderless() {
			label := messages.EnterBorderlessMode
			if state.borderless.enabled {
				label = messages.ExitBorderlessMode
			}
			palette.add(label, hitBorderlessToggle)
			if state.borderlessActive() && !state.broadcastOn() {
				if state.borderlessBarVisible() {
					palette.add(messages.HideBorderlessBar, hitHideBorderlessBar)
				} else {
					palette.add(messages.ShowBorderlessBar, hitShowBorderlessBar)
				}
			}
		}
		if full {
			palette.add(messages.SettingsInterfaceTerminalOnlyOn, hitTerminalOnlyToggle)
		} else {
			palette.add(messages.SettingsInterfaceTerminalOnlyOff, hitTerminalOnlyToggle)
		}
	}
	if state.sftpManagersAvailable() {
		palette.add(messages.SFTPWindow.Title, hitCommandPaletteSFTP)
	}
	state.devAddPaletteCommands(palette)
	if state.options.NewWindow != nil {
		palette.add(messages.NewWindow, hitNewWindow)
	}
	palette.add(messages.LocalTerminal, hitHostsLocalTerminal)
	if len(state.closedLocalTabs) > 0 {
		palette.add(messages.ReopenLocalTab, hitReopenLocalTab)
	}
	if state.canStartElevated() {
		palette.add(messages.LocalTerminalElevated, hitLocalTerminalElevated)
	}
	if full {
		palette.add(messages.NewHost, hitAddHost)
		palette.add(messages.NewGroup, hitNewHostGroup)
		palette.add(messages.SSHConfigImport, hitImportSSHConfig)
		if !browserPlatform() {
			palette.add(messages.Tools.ImportSessions, hitImportSessions)
		}
		for _, host := range state.hosts {
			palette.addDetailed(messages.Connect+" "+host.Label, state.sessionAddress(host), hitConnectPickList.At(int(host.ID)))
			entry := &palette.entries[len(palette.entries)-1]
			entry.primary = host.Label
			entry.searchOnly = true
		}
	}
	if state.hostsPanelRevealable() && full {
		palette.add(messages.HostsPanel.Toggle, hitHostsPanel)
	}
	if state.deck.ActiveWorkspace() != 0 && !state.elevated {
		palette.add(messages.AIPanel.Toggle, hitAIToggle)
	}
	if _, ok := state.sessionByIDPointer(state.activeSessionID); ok {
		palette.add(messages.PanePrevious, hitPanePrevious)
		palette.add(messages.PaneNext, hitPaneNext)
		palette.add(messages.PaneSplitHorizontal, hitPaneSplitHorizontal)
		palette.add(messages.PaneSplitVertical, hitPaneSplitVertical)
		palette.add(messages.PaneClose, hitPaneClose)
		// Maximizing needs a split: with one pane the command would silently do
		// nothing, so the palette does not offer it.
		if layout, ok := state.deck.Layout(state.deck.ActiveWorkspace()); ok && layout.Len() > 1 {
			palette.add(messages.PaneMaximizeToggle, hitPaneMaximize)
		}
		palette.add(messages.MenuRenameTerminal, hitPaneRename)
		if full {
			palette.add(messages.SFTPOpen, hitSFTPOpen)
		}
		if session, _ := state.sessionByIDPointer(state.activeSessionID); session != nil && full {
			if session.canViewRemoteLogs() {
				title := messages.RemoteLogs.Title
				if session.isADBLogcatHost() {
					title = messages.RemoteLogs.LogcatTitle
				}
				palette.add(title, hitServerLogs)
			}
			if muxHost(session) {
				palette.add(messages.Mux.Title, hitMuxToggle)
			}
			if _, ok := state.localProxyTarget(session); ok && !session.host.isDesktop() {
				palette.addDetailed(messages.LocalProxy.Title, state.sessionAddress(session.host), hitLocalProxyOpen)
			}
		}
		if session, _ := state.sessionByIDPointer(state.activeSessionID); session != nil && full && state.remoteToolsOffered(session) {
			palette.add(messages.Tools.RemoteContainersMenu, hitContainerToolsOpenOnly)
			palette.add(messages.Tools.RemoteProcessesMenu, hitProcessToolsOpenOnly)
		}
		if state.historyPanelAllowed(state.deck.ActiveWorkspace()) {
			palette.add(messages.History.Title, hitHistoryOpen)
		}
		palette.add(messages.Completion.Title, hitCompletionOpen)
		palette.add(messages.ConnRetry, hitConnRetry)
		palette.add(messages.ConnExportLog, hitConnExport)
		if state.broadcastOn() {
			palette.add(messages.Tools.BroadcastStop, hitBroadcastTab)
		} else {
			if state.paneInSplit(state.activeSessionID) {
				palette.add(messages.Tools.BroadcastStart, hitBroadcastTab)
			}
			palette.add(messages.Tools.BroadcastAllStart, hitBroadcastAll)
		}
		for index, entry := range state.snippets.list {
			if !full {
				break
			}
			palette.addDetailed(fmt.Sprintf(messages.Tools.SnippetPaletteFmt, entry.Name), state.snippetTargetDetail(&entry), hitSnippetSendList.At(index))
			last := &palette.entries[len(palette.entries)-1]
			last.primary = entry.Name
			last.setSnippet(&entry)
			last.recencyHint = commandChipPreview(entry.Note)
		}
	}
	for index := range state.sessions {
		session := &state.sessions[index]
		palette.add(fmt.Sprintf(messages.CommandSwitchSessionFmt, session.Title), hitCommandSessionList.At(int(session.ID)))
		palette.entries[len(palette.entries)-1].primary = session.Title
	}
	palette.rawQuery = ""
	palette.query = ""
	palette.filtered = false
	state.refreshCommandPalette()
}

func (palette *commandPalette) add(label string, target gfx.ID) {
	palette.addDetailed(label, "", target)
}

func (palette *commandPalette) addDetailed(label, detail string, target gfx.ID) {
	palette.entries = append(palette.entries, commandPaletteEntry{
		label: label, primary: label, detail: detail, search: strings.ToLower(label + " " + detail), target: target,
	})
}

func (entry *commandPaletteEntry) setSnippet(item *snippet) {
	entry.pinyin = item.Name
	entry.command = item.Command
	entry.search += " " + strings.ToLower(item.Command)
	if item.Note != "" {
		entry.search += " " + strings.ToLower(item.Note)
	}
}

// addHeader names a group in the new-tab picker: a row to read, not to choose.
func (palette *commandPalette) addHeader(label, detail string) {
	palette.entries = append(palette.entries, commandPaletteEntry{label: label, detail: detail, header: true})
}

type paletteMatchTier uint8

const (
	paletteMatchExtra   paletteMatchTier = 1
	paletteMatchDetail  paletteMatchTier = 2
	paletteMatchPrimary paletteMatchTier = 3
)

type commandPaletteMatch struct {
	index  int
	tier   paletteMatchTier
	score  int
	length int
}

// paletteQueryMinScore returns the minimum fuzzy score accepted for a query so
// widely scattered non-boundary character hits (for example matching "beta"
// across a 50-character sentence) are excluded while literal substring and
// boundary/acronym matches still pass.
func paletteQueryMinScore(rawQuery string) int {
	const basePerRune = 16
	count := 0
	for _, r := range rawQuery {
		if !unicode.IsSpace(r) {
			count++
		}
	}
	return count * basePerRune
}

// scorePaletteField scores one original-case field against the compiled fuzzy query
// and accepts either strong fuzzy matches or multi-word literal substring hits.
func scorePaletteField(index int, field string, tier paletteMatchTier, compiled fuzzy.Query, minScore int, words []string) (commandPaletteMatch, bool) {
	if field == "" {
		return commandPaletteMatch{}, false
	}
	score, ok := compiled.Score(field)
	if !ok {
		return commandPaletteMatch{}, false
	}
	if score >= minScore || matchesSearchWords(strings.ToLower(field), words) {
		return commandPaletteMatch{index: index, tier: tier, score: score, length: len(field)}, true
	}
	return commandPaletteMatch{}, false
}

// scorePaletteEntry matches a non-connect entry against a non-empty query.
// Primary names (without wrapper prefixes such as "Snippet: ") rank above group
// or shortcut details, which rank above command bodies and full-label fallbacks.
func scorePaletteEntry(index int, entry *commandPaletteEntry, compiled fuzzy.Query, minScore int, words []string) (commandPaletteMatch, bool) {
	primary := entry.primaryName()
	if match, ok := scorePaletteField(index, primary, paletteMatchPrimary, compiled, minScore, words); ok {
		return match, true
	}
	if match, ok := scorePaletteField(index, entry.detail, paletteMatchDetail, compiled, minScore, words); ok {
		return match, true
	}
	wordHit := matchesSearchWords(entry.search, words)
	if entry.command != "" {
		if score, ok := compiled.Score(entry.command); ok && (score >= minScore || wordHit) {
			if wordHit {
				// Keep literal substring/word hits inside long commands ahead of
				// scattered subsequence-only matches and cross-field fallbacks.
				score = max(score, 0) + 100
			}
			return commandPaletteMatch{index: index, tier: paletteMatchExtra, score: score, length: len(entry.command)}, true
		}
	}
	if wordHit {
		return commandPaletteMatch{index: index, tier: paletteMatchExtra, score: 0, length: len(entry.search)}, true
	}
	if entry.pinyin != "" && matchesPinyinWords(entry.pinyin, words) {
		return commandPaletteMatch{index: index, tier: paletteMatchPrimary, score: 0, length: len(primary)}, true
	}
	return commandPaletteMatch{}, false
}

// scoreLiteralPaletteEntry keeps the name, detail and command ranking for
// literal word matches. A match across fields still qualifies at the end.
func scoreLiteralPaletteEntry(index int, entry *commandPaletteEntry, query string, words []string) (commandPaletteMatch, bool) {
	if !matchesSearchWords(entry.search, words) {
		return commandPaletteMatch{}, false
	}
	for _, candidate := range [...]struct {
		field string
		tier  paletteMatchTier
	}{
		{entry.primaryName(), paletteMatchPrimary},
		{entry.detail, paletteMatchDetail},
		{entry.command, paletteMatchExtra},
	} {
		field := strings.ToLower(candidate.field)
		if !matchesSearchWords(field, words) {
			continue
		}
		score := 1
		if field == query {
			score = 2
		}
		return commandPaletteMatch{index: index, tier: candidate.tier, score: score, length: len(candidate.field)}, true
	}
	return commandPaletteMatch{index: index, tier: paletteMatchExtra, length: len(entry.search)}, true
}

// matchesPinyinWords reports whether every keyword spells the name in pinyin,
// the way the connect picker searches hosts, so "gj" finds 关机. A keyword that
// is not lower-case Latin letters or digits is left to the text search; words
// arrive lowercased from the palette query.
func matchesPinyinWords(name string, words []string) bool {
	if len(words) == 0 {
		return false
	}
	for _, word := range words {
		normalized := normalizePinyinQuery(word)
		if !pinyinKeyword(normalized) || !pinyin.Match(name, normalized) {
			return false
		}
	}
	return true
}

func (state *State) refreshCommandPalette() {
	palette := &state.commandPalette
	rawQuery := strings.TrimSpace(palette.search.String())
	if palette.filtered && rawQuery == palette.rawQuery {
		return
	}
	palette.dropFallback()
	if palette.connect && !palette.workspaces && state.recentConnectSort {
		state.rebuildRecentConnectPicker(rawQuery)
		return
	}
	query := strings.ToLower(rawQuery)
	var keywords []string
	var compiled fuzzy.Query
	var minScore int
	if query != "" {
		keywords = strings.Fields(query)
		if !palette.connect && !state.exactSearch {
			compiled = fuzzy.Compile(rawQuery)
			minScore = paletteQueryMinScore(rawQuery)
		}
	}
	palette.rawQuery = rawQuery
	palette.query = query
	palette.filtered = true
	palette.visible = palette.visible[:0]
	palette.matches = palette.matches[:0]
	for index := range palette.entries {
		entry := &palette.entries[index]
		if entry.header {
			// A search shows the group beside each matching host instead.
			if query == "" {
				palette.visible = append(palette.visible, index)
			}
			continue
		}
		if entry.searchOnly && query == "" && !palette.localShells {
			continue
		}
		if entry.groupFolded && query == "" {
			continue
		}
		if query != "" {
			if palette.connect {
				if !matchesConnectWordsMode(entry.search, entry.label, keywords, state.exactSearch) {
					continue
				}
			} else {
				var match commandPaletteMatch
				var ok bool
				if state.exactSearch {
					match, ok = scoreLiteralPaletteEntry(index, entry, query, keywords)
				} else {
					match, ok = scorePaletteEntry(index, entry, compiled, minScore, keywords)
				}
				if ok {
					palette.matches = append(palette.matches, match)
				}
				continue
			}
		}
		palette.visible = append(palette.visible, index)
	}
	if query != "" && !palette.connect && len(palette.matches) > 0 {
		sort.SliceStable(palette.matches, func(i, j int) bool {
			a, b := palette.matches[i], palette.matches[j]
			if a.tier != b.tier {
				return a.tier > b.tier
			}
			if a.score != b.score {
				return a.score > b.score
			}
			if a.length != b.length {
				return a.length < b.length
			}
			return a.index < b.index
		})
		for _, match := range palette.matches {
			palette.visible = append(palette.visible, match.index)
		}
	}
	// In the connect picker (default view), append quick-connect candidates
	// after filtered matches when the query names a valid target.
	if rawQuery != "" && palette.connect && !palette.workspaces && !palette.switching() {
		state.appendConnectPickerQuickEntries(rawQuery)
	}
	// A target the user typed is the last thing the palette offers: when nothing
	// else answered the search, creating the host it names is the next step.
	if query != "" && !palette.connect && !palette.snippets && len(palette.visible) == 0 {
		if entry, ok := state.newHostFallback(rawQuery); ok {
			palette.entries = append(palette.entries, entry)
			palette.fallback, palette.fallbackShown = len(palette.entries)-1, true
			palette.visible = append(palette.visible, palette.fallback)
		}
	}
	palette.selected = max(palette.choiceAt(0, 1), 0)
	palette.scroll = 0
	if palette.scrollState != nil {
		palette.scrollState.ScrollTo(0)
	}
}

// dropFallback takes back the New Host row a search added for a typed target,
// so the list's own entries are what the next search filters.
func (palette *commandPalette) dropFallback() {
	if palette.fallbackShown && palette.fallback < len(palette.entries) {
		palette.entries = palette.entries[:palette.fallback]
	}
	palette.fallbackShown = false
}

// newHostFallback is the row a typed target offers when nothing else answers
// the search: the New Host command carrying the target, so choosing it opens the
// form on that endpoint instead of an empty one. Text that names a saved host
// gets no row, since it means that host rather than a new one.
func (state *State) newHostFallback(rawQuery string) (commandPaletteEntry, bool) {
	if state.terminalOnly {
		return commandPaletteEntry{}, false
	}
	typed := strings.TrimSpace(rawQuery)
	// A bastion link names an asset it already knows; it is not an address the
	// New Host form could carry.
	if hasScheme(typed, "jms://") {
		return commandPaletteEntry{}, false
	}
	parsed, err := parseConnection(typed)
	if err != nil {
		return commandPaletteEntry{}, false
	}
	parsed = state.resolveFileTarget(parsed)
	for _, host := range state.hosts {
		if strings.EqualFold(host.Label, typed) || strings.EqualFold(host.Address, typed) {
			return commandPaletteEntry{}, false
		}
		if targetNamesHost(host, parsed) || (!parsed.explicitProtocol && targetNamesEndpoint(host, parsed)) {
			return commandPaletteEntry{}, false
		}
	}
	label := state.messages.NewHost + " " + redactLaunchText(typed)
	return commandPaletteEntry{label: label, primary: label, newHost: true}, true
}

// openNewHostFromTarget opens the New Host form on a target typed into the
// command palette, with the endpoint, its login and the protocol the text named
// already filled in.
func (state *State) openNewHostFromTarget(rawQuery string) {
	parsed, err := parseConnection(strings.TrimSpace(rawQuery))
	if err != nil {
		return
	}
	state.closeCommandPalette()
	state.openHostDialog()
	state.prefillHostDialogFromConnection(parsed)
}

// prefillHostDialogFromConnection populates an open New Host dialog from a
// parsed connection target.
func (state *State) prefillHostDialogFromConnection(parsed connection) {
	editor := &state.editor
	if parsed.files && parsed.protocol == protocolSSH {
		parsed.protocol = protocolSFTP
	}
	if parsed.protocol != editor.protocol {
		editor.setProtocol(parsed.protocol)
	}
	editor.address.Insert(parsed.host)
	editor.user.Insert(parsed.user)
	// The port is the one the target named, or the protocol's default that the
	// text left out; either way it is what such a connection would use.
	editor.port = text.Editor{}
	editor.port.Insert(strconv.Itoa(int(parsed.port)))
	editor.viaSSH, editor.ftpMode = parsed.viaSSH, parsed.ftpMode
	if parsed.alternateShell != "" {
		editor.alternateShell.Insert(parsed.alternateShell)
	}
	if parsed.desktopSize != (desktopSize{}) {
		editor.resolution = desktopSizeChoice(parsed.desktopSize)
		editor.resolutionCustom = text.Editor{}
		if editor.resolution == customDesktopSize {
			editor.resolutionCustom.Insert(parsed.desktopSize.String())
		}
	}
}

// choiceAt returns the first choice from index and in direction, stepping over
// headings. It returns -1 when the direction runs out of choices.
func (palette *commandPalette) choiceAt(index, direction int) int {
	for index >= 0 && index < len(palette.visible) {
		if entry := &palette.entries[palette.visible[index]]; !entry.header || entry.folds() {
			return index
		}
		index += direction
	}
	return -1
}

const commandPaletteRowStep float32 = commandPaletteRowPitch
const commandPaletteListHeight float32 = commandPaletteVisibleRows*commandPaletteRowStep - 4

func (palette *commandPalette) contentHeight() float32 {
	if palette.usesSnippetTree() {
		return float32(len(palette.visible)) * commandPaletteRowStep
	}
	return max(0, float32(len(palette.visible))*commandPaletteRowStep-4)
}

func (palette *commandPalette) viewportHeight() float32 {
	if palette.snippets && palette.listRect.Height > 0 {
		return palette.listRect.Height
	}
	return commandPaletteListHeight
}

func (palette *commandPalette) maxScroll() float32 {
	return max(0, palette.contentHeight()-palette.viewportHeight())
}

// follow scrolls just enough to reveal the selected row.
func (palette *commandPalette) follow() {
	top := float32(palette.selected) * commandPaletteRowStep
	palette.scroll = min(max(palette.scroll, top+30-palette.viewportHeight()), top)
	palette.scroll = min(max(palette.scroll, 0), palette.maxScroll())
	if palette.scrollState != nil {
		palette.scrollState.ScrollTo(palette.scroll)
	}
}

// rowAtY includes the two pixels of hit area above each row.
func (palette *commandPalette) rowAtY(y float32) int {
	return int((y - palette.listRect.Y + palette.scroll + 2) / commandPaletteRowStep)
}

func (state *State) scrollCommandPalette(event gfx.ScrollEvent) gfx.EventResult {
	state.refreshCommandPalette()
	palette := &state.commandPalette
	before, selected := palette.scroll, palette.selected
	step := event.StepY(commandPaletteRowStep)
	if event.Pages != 0 {
		step = event.StepYIn(commandPaletteRowStep, palette.listRect.Height)
	}
	palette.scroll = min(max(palette.scroll+step, 0), palette.maxScroll())
	if palette.scrollState != nil {
		palette.scrollState.ScrollTo(palette.scroll)
	}
	// The new-tab picker keeps its selection while scrolling, like the font picker.
	// Other palettes resolve the row at the pointer after moving content.
	if !palette.connect && event.DeltaY != 0 && pointInRect(event.X, event.Y, palette.listRect) {
		row := palette.rowAtY(event.Y)
		if row >= 0 && row < len(palette.visible) && !palette.entries[palette.visible[row]].isLabel() {
			palette.selected = row
		}
	}
	return gfx.EventResult{Handled: true, Repaint: before != palette.scroll || selected != palette.selected}
}

func (state *State) clickCommandPalette(id gfx.ID) {
	switch id {
	case hitCommandPaletteDismiss, hitCommandPaletteClose:
		state.dismissCommandPalette()
	case hitComposeCheck:
		state.toggleComposer()
		return
	case hitCommandsBarToggle:
		// The bar's checkbox is a control of the picker's chrome, not a row of
		// its searchable list. It switches in place without closing the dialog.
		state.toggleCommandBarFromPicker()
		return
	case hitSnippetPickerAdd:
		state.closeCommandPalette()
		state.startInlineSnippetDraft("")
		return
	case hitConnectPickAdd:
		if state.connectPickerAddHostVisible() {
			state.openHostDialogFromConnectPicker()
		}
		return
	case hitCommandPaletteSearch:
		return
	default:
		if state.clickSnippetSend(id) {
			return
		}
		if (id == hitConnectPickLocalElevated || id.Scope() == hitConnectPickShellElevated) && state.startElevatedFromPicker(id) {
			return
		}
		if id == hitConnectPickShellPicker {
			state.setLocalShellsExpanded(!state.commandPalette.localShells)
			state.rebuildCommandPalette()
			return
		}
		// The pencil of a host row opens the host for editing instead of
		// connecting: the palette closes and the edit dialog takes over.
		if id.Scope() == hitConnectPickEdit {
			state.openEditHostID(uint32(item(id)))
			return
		}
		visible, ok := id.In(hitCommandPaletteItems)
		if !ok {
			return
		}
		state.refreshCommandPalette()
		if visible >= len(state.commandPalette.visible) {
			return
		}
		state.executeCommandPalette(visible)
	}
}

func (state *State) executeCommandPalette(visible int) {
	palette := &state.commandPalette
	if visible < 0 || visible >= len(palette.visible) {
		return
	}
	entry := &palette.entries[palette.visible[visible]]
	if entry.quickConnect != nil {
		conn := *entry.quickConnect
		state.closeCommandPalette()
		state.pendingWorkspace, state.pendingPane = 0, 0
		state.connectParsedInNewTab(conn)
		if state.modal == modalNone && state.terminalPage() && state.pendingFocus.IsZero() {
			state.returnKeyboardToTerminal()
		}
		return
	}
	if entry.newHost {
		state.openNewHostFromTarget(palette.rawQuery)
		return
	}
	if entry.folds() {
		if palette.connect {
			state.foldConnectGroup(entry.foldKey, !entry.expanded)
		} else {
			state.foldSnippetGroup(entry.foldKey, !entry.expanded)
		}
		return
	} else if entry.checkable {
		state.toggleSendSession(uint32(item(entry.target)))
		return
	}
	target := palette.entries[palette.visible[visible]].target
	if target.IsZero() {
		return
	}
	// In batch mode neither a row click nor Return in the search field
	// may fall through to execution on the active terminal.
	if palette.snippets && state.snippetSend.target == sendAll {
		if index, ok := target.In(hitSnippetSendList); ok {
			state.fillSnippetSend(index)
			return
		}
	}
	switching, switchSession := palette.switching(), palette.switchSession
	state.closeCommandPalette()
	if switching {
		state.chooseSwitchConnection(switchSession, target)
		return
	}
	// The entry stands for the row rather than being it, so the row's icon stays
	// still: only a click on the row itself plays its motion.
	state.click(target, false)
	if state.modal == modalNone && state.terminalPage() && state.pendingFocus.IsZero() {
		state.returnKeyboardToTerminal()
	}
}

func (state *State) commandPalettePointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	if state.modal != modalCommandPalette || event.Kind != gfx.PointerMove {
		return gfx.EventResult{}, false
	}
	palette := &state.commandPalette
	row, ok := palette.rowIndex(event.Target)
	if !ok {
		// The pencil, shell arrow and shield own their clicks, but hovering
		// them should still select the row behind them.
		if !palette.connect || event.Captured || !connectPickerRowControl(event.Target) {
			return gfx.EventResult{}, false
		}
		row = palette.rowAtY(event.Y)
	}
	if row < 0 || row >= len(palette.visible) || palette.entries[palette.visible[row]].isLabel() {
		return gfx.EventResult{}, false
	}
	if palette.selected != row {
		palette.selected = row
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{}, false
}

// palettePageOwns reports whether target is declared by the workbench page:
// one of its own elements, or the body of the palette's Dialog, which ui.Dialog
// names in the application's dialog scope rather than the page root.
func palettePageOwns(target gfx.ID) bool {
	return windowPageOwns(target) || tree.Within(target.Scope(), dialogScope.Scope())
}

func (state *State) commandPaletteKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.modal != modalCommandPalette {
		return gfx.EventResult{}, false
	}
	state.refreshCommandPalette()
	palette := &state.commandPalette
	if event.Key == gfx.KeyEscape {
		state.dismissCommandPalette()
		return gfx.EventResult{Handled: true, Repaint: true, Focus: state.modalReturnFocus()}, true
	}
	// WindowConfig gives the controls the workbench page declares their own keys:
	// the sort switch's arrows are the page's roving, and the rest of its keys
	// are the page's. Enter or Space puts the keyboard back in the search field
	// so typing filters the list.
	if palette.connect {
		if palettePageOwns(event.Target) {
			if event.Key == gfx.KeyEnter || event.Key == gfx.KeySpace {
				return gfx.EventResult{Handled: true, Focus: hitCommandPaletteSearch}, true
			}
		}
	}
	if palette.snippets {
		// The send target is a page Choice in the body: its arrows are the
		// page's. The other keys of the form stay the palette's.
		if state.snippetSend.target == sendCurrent && event.Target == hitSnippetSendInput && event.Key == gfx.KeyEnter {
			if !event.Release && !event.Repeat && !state.snippetSend.input.CompositionActive() {
				if event.Modifiers == gfx.ModifierShift {
					state.snippetSend.input.Insert("\n")
				} else if event.Modifiers == 0 {
					state.submitSend()
				}
			}
			return gfx.EventResult{Handled: true, Repaint: true}, true
		}
	}
	inSearch := event.Target == hitCommandPaletteSearch
	focusedRow, inItems := palette.rowIndex(event.Target)
	if inItems && palette.snippets && focusedRow < len(palette.visible) {
		palette.selected = focusedRow
	}
	if !inSearch && !inItems {
		return gfx.EventResult{}, false
	}
	if result, handled := state.snippetPickerOrderKey(event); handled {
		return result, true
	}
	// Shift+Enter opens the chosen shell with administrator rights, as the
	// shield beside the row does.
	if palette.connect && event.Key == gfx.KeyEnter && event.Modifiers&gfx.ModifierShift != 0 && !event.Repeat &&
		palette.selected >= 0 && palette.selected < len(palette.visible) {
		if state.startElevatedFromPicker(palette.entries[palette.visible[palette.selected]].target) {
			return gfx.EventResult{Handled: true, Repaint: true, Focus: state.modalReturnFocus()}, true
		}
	}
	if inSearch && event.Key == gfx.KeyEnter && !event.Repeat {
		state.executeCommandPalette(palette.selected)
		return gfx.EventResult{Handled: true, Repaint: true, Focus: state.modalReturnFocus()}, true
	}
	if inItems && (event.Key == gfx.KeyEnter || event.Key == gfx.KeySpace) && !event.Repeat {
		state.executeCommandPalette(palette.selected)
		return gfx.EventResult{Handled: true, Repaint: true, Focus: state.modalReturnFocus()}, true
	}
	row := palette.selected
	if palette.snippets && !event.Repeat && row >= 0 && row < len(palette.visible) {
		// A group row opens with Right and closes with Left, like a tree.
		if entry := &palette.entries[palette.visible[row]]; entry.folds() && (inItems || inSearch && palette.search.String() == "") {
			switch {
			case event.Key == gfx.KeyRight && !entry.expanded, event.Key == gfx.KeyLeft && entry.expanded:
				state.foldSnippetGroup(entry.foldKey, event.Key == gfx.KeyRight)
				return gfx.EventResult{Handled: true, Repaint: true}, true
			}
		}
	}
	if palette.connect && !event.Repeat && row >= 0 && row < len(palette.visible) {
		if entry := &palette.entries[palette.visible[row]]; entry.folds() && (inItems || inSearch && palette.search.String() == "") {
			switch event.Key {
			case gfx.KeyRight:
				if !entry.expanded {
					state.foldConnectGroup(entry.foldKey, true)
					return gfx.EventResult{Handled: true, Repaint: true}, true
				}
				return gfx.EventResult{Handled: true}, true
			case gfx.KeyLeft:
				if entry.expanded {
					state.foldConnectGroup(entry.foldKey, false)
					return gfx.EventResult{Handled: true, Repaint: true}, true
				}
				return gfx.EventResult{Handled: true}, true
			}
		}
	}
	if inItems && palette.connect && !event.Repeat {
		toggleShells := func(expand bool) (gfx.EventResult, bool) {
			if palette.localShells == expand {
				return gfx.EventResult{}, false
			}
			state.setLocalShellsExpanded(expand)
			state.rebuildCommandPalette()
			first := palette.choiceAt(0, 1)
			if first < 0 {
				return gfx.EventResult{Handled: true, Repaint: true}, true
			}
			return gfx.EventResult{Handled: true, Repaint: true, Focus: palette.rowID(first), FocusVisible: true}, true
		}
		switch event.Key {
		case gfx.KeyRight:
			if row >= 0 && row < len(palette.visible) {
				entry := palette.entries[palette.visible[row]]
				if entry.target == hitConnectPickLocal && localShellSettingVisible() && state.visibleShellCount() > 1 {
					return toggleShells(true)
				}
			}
		case gfx.KeyLeft:
			return toggleShells(false)
		}
	}
	move := func(selected, direction int) (gfx.EventResult, bool) {
		if len(palette.visible) == 0 {
			return gfx.EventResult{Handled: true}, true
		}
		selected = palette.choiceAt(selected, direction)
		if selected < 0 {
			// New-tab arrows continue from the opposite edge. For page jumps
			// and other palettes, scan back from the edge we just passed.
			wrap := palette.connect && !palette.switching() && (event.Key == gfx.KeyUp || event.Key == gfx.KeyDown)
			if !wrap {
				direction = -direction
			}
			if direction > 0 {
				selected = palette.choiceAt(0, 1)
			} else {
				selected = palette.choiceAt(len(palette.visible)-1, -1)
			}
		}
		if selected < 0 {
			return gfx.EventResult{Handled: true}, true
		}
		palette.selected = selected
		palette.follow()
		if inSearch && (!palette.usesSnippetTree() || palette.search.String() != "") {
			return gfx.EventResult{Handled: true, Repaint: true, Focus: hitCommandPaletteSearch}, true
		}
		return gfx.EventResult{
			Handled: true, Repaint: true,
			Focus: palette.rowID(palette.selected), FocusVisible: true,
		}, true
	}
	switch event.Key {
	case gfx.KeyUp:
		return move(row-1, -1)
	case gfx.KeyDown:
		return move(row+1, 1)
	case gfx.KeyPageUp:
		return move(row-commandPaletteVisibleRows, -1)
	case gfx.KeyPageDown:
		return move(row+commandPaletteVisibleRows, 1)
	}
	if inItems {
		switch event.Key {
		case gfx.KeyHome:
			return move(0, 1)
		case gfx.KeyEnd:
			return move(len(palette.visible)-1, -1)
		}
	}
	return gfx.EventResult{}, false
}

// modalReturnFocus resolves where keyboard focus should land once a command
// palette action or dismissal finishes.
func (state *State) modalReturnFocus() gfx.ID {
	if state.modal == modalNone && state.terminalPage() {
		return state.pendingFocus
	}
	return gfx.ID{}
}
