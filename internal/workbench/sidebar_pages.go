package workbench

import (
	"slices"
	"strings"

	"github.com/vivaui/viva/gfx"
)

// navPage names one page's way in on the sidebar. The names are what the saved
// hidden set refers to, so the file keeps its meaning if a section is ever
// renumbered or the rows are reordered.
type navPage uint8

const (
	navPageHosts navPage = iota
	navPageWorkspaces
	navPageMonitor
	navPageSessionLogs
	navPageKeychain
	navPageProxies
	navPageForwards
	navPageKnownHosts
	navPageSnippets
	navPageNotes
	navPagePathCommands
	navPageCount
)

// navHidden is the set of pages the sidebar leaves out. Hiding a page takes away
// only its row: the page keeps its section, its shortcuts, its command-palette
// entry and its state, so it is still reachable and nothing moves when it is
// shown again.
type navHidden uint16

func (hidden navHidden) has(page navPage) bool {
	return page < navPageCount && hidden&(navHidden(1)<<page) != 0
}

func (hidden navHidden) set(page navPage, hiddenNow bool) navHidden {
	if page >= navPageCount {
		return hidden
	}
	if hiddenNow {
		return hidden | (navHidden(1) << page)
	}
	return hidden &^ (navHidden(1) << page)
}

// key is the name a hidden page keeps in the state file.
func (page navPage) key() string {
	switch page {
	case navPageHosts:
		return "hosts"
	case navPageWorkspaces:
		return "workspaces"
	case navPageMonitor:
		return "dashboard"
	case navPageSessionLogs:
		return "session-logs"
	case navPageKeychain:
		return "keychain"
	case navPageProxies:
		return "proxies"
	case navPageForwards:
		return "forwards"
	case navPageKnownHosts:
		return "known-hosts"
	case navPageSnippets:
		return "snippets"
	case navPageNotes:
		return "notes"
	case navPagePathCommands:
		return "path-commands"
	}
	return ""
}

func navPageFromKey(key string) (navPage, bool) {
	for page := navPageHosts; page < navPageCount; page++ {
		if page.key() == key {
			return page, true
		}
	}
	return 0, false
}

// savedKeys lists the hidden pages in sidebar order, as the keys the state file
// holds. Hosts is never among them: it is the page the application opens on.
func (hidden navHidden) savedKeys() []string {
	var keys []string
	for page := navPageHosts; page < navPageCount; page++ {
		if page != navPageHosts && hidden.has(page) {
			keys = append(keys, page.key())
		}
	}
	return keys
}

// hiddenNavPages reads a saved hidden set. A key this build does not know is
// dropped, so a state file from a newer build loses nothing the user can see
// here, and hosts is never hidden.
func hiddenNavPages(keys []string) navHidden {
	var hidden navHidden
	for _, key := range keys {
		page, ok := navPageFromKey(strings.TrimSpace(key))
		if !ok || page == navPageHosts {
			continue
		}
		hidden = hidden.set(page, true)
	}
	return hidden
}

// sidebarPage is one page's row on the sidebar: the identity it answers a press
// to, its icon, and the section it shows.
type sidebarPage struct {
	page    navPage
	id      gfx.ID
	icon    uint8
	section uint8
}

// sidebarPages is the sidebar's table and its default order: the order a window
// shows until the user moves a row in Settings. Hosts heads it by default and
// cannot be hidden: it is the page the application opens on. Settings is not
// here because it is declared beside the local-terminal row at the bottom, and
// is always shown.
var sidebarPages = [...]sidebarPage{
	{navPageHosts, hitHosts, iconHosts, sectionHosts},
	{navPageWorkspaces, hitWorkspaces, iconColumns2, sectionWorkspaces},
	{navPageMonitor, hitDashboard, iconGauge, sectionDashboard},
	{navPageSessionLogs, hitSessionLogs, iconFileClock, sectionSessionLogs},
	{navPageKeychain, hitKeychain, iconKey, sectionKeys},
	{navPageProxies, hitProxies, iconGlobe, sectionProxies},
	{navPageForwards, hitPortForwarding, iconForward, sectionForwards},
	{navPageKnownHosts, hitKnownHosts, iconKnown, sectionKnownHosts},
	// navPageSnippets is retired: the Paths & Commands page took its place. The
	// enum keeps its value so saved hidden bits and page order stay valid.
	{navPagePathCommands, hitPathCommands, iconFolderOpen, sectionPathCommands},
	{navPageNotes, hitNotes, iconNotebook, sectionNotes},
}

// sidebarPageFor names a page's row in the table.
func sidebarPageFor(page navPage) (sidebarPage, bool) {
	for _, item := range sidebarPages {
		if item.page == page {
			return item, true
		}
	}
	return sidebarPage{}, false
}

// navPages is the sidebar's rows in the order the user arranged them, or the
// table's own order when no row has been moved.
func (state *State) navPages() []sidebarPage {
	if state.navRows == nil {
		return sidebarPages[:]
	}
	return state.navRows
}

// setNavOrder restores the saved order. A key this build does not know is
// dropped, a page named twice is kept once, and a page the file does not name
// is appended in the table's order, so a page added later still shows. An order
// that comes to the table's own is not kept: the default writes nothing.
func (state *State) setNavOrder(keys []string) {
	state.navRows = nil
	if len(keys) == 0 {
		return
	}
	pages := make([]sidebarPage, 0, len(sidebarPages))
	var seen [navPageCount]bool
	for _, key := range keys {
		page, ok := navPageFromKey(strings.TrimSpace(key))
		if !ok || page >= navPageCount || seen[page] {
			continue
		}
		item, ok := sidebarPageFor(page)
		if !ok {
			continue
		}
		seen[page] = true
		pages = append(pages, item)
	}
	for _, item := range sidebarPages {
		if !seen[item.page] {
			pages = append(pages, item)
		}
	}
	if !slices.Equal(pages, sidebarPages[:]) {
		state.navRows = pages
	}
}

// navOrderKeys lists the sidebar's rows in their order, as the keys the state
// file holds. The table's own order is the default, and is not written.
func (state *State) navOrderKeys() []string {
	if state.navRows == nil {
		return nil
	}
	keys := make([]string, 0, len(state.navRows))
	for _, item := range state.navRows {
		keys = append(keys, item.page.key())
	}
	return keys
}

// moveSidebarPage puts the row at from before row to (the number of rows for
// the end), as ListState.Reorder says.
func (state *State) moveSidebarPage(from, to int) {
	pages := slices.Clone(state.navPages())
	if from < 0 || from >= len(pages) || to < 0 || to > len(pages) {
		return
	}
	item := pages[from]
	if from < to {
		to--
		copy(pages[from:to], pages[from+1:to+1])
	} else {
		copy(pages[to+1:from+1], pages[to:from])
	}
	pages[to] = item
	if slices.Equal(pages, sidebarPages[:]) {
		state.navRows = nil
	} else {
		state.navRows = pages
	}
	// The dialog lists these rows; the list's keys and labels read the pages.
	state.sidebarEditor.pages = state.navPages()
	state.save()
}

// navPageLabel is a page's name as the sidebar and the settings row show it.
func (state *State) navPageLabel(page navPage) string {
	m := state.messages
	switch page {
	case navPageHosts:
		return m.NavHosts
	case navPageWorkspaces:
		return m.NavWorkspaces
	case navPageMonitor:
		return m.Dashboard.Title
	case navPageSessionLogs:
		return m.SessionLogs.Title
	case navPageKeychain:
		return m.NavKeychain
	case navPageProxies:
		return m.NavProxies
	case navPageForwards:
		return m.NavPortForwarding
	case navPageKnownHosts:
		return m.NavKnownHosts
	case navPageSnippets:
		return m.NavSnippets
	case navPagePathCommands:
		return m.NavPathCommands
	case navPageNotes:
		return state.noteText("Notes", "笔记")
	}
	return ""
}
