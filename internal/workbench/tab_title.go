package workbench

import (
	"os"
	"slices"
	"strings"

	"motty/internal/localshell"
	layoutcore "motty/internal/workspace"
)

type tabTitleMode string

const (
	tabTitleConnection tabTitleMode = "connection"
	tabTitleTerminal   tabTitleMode = "terminal"
	tabTitleDirectory  tabTitleMode = "directory"
)

// tabLabel follows the active pane without changing the saved workspace name.
// A local tab whose pane runs a coding agent takes the agent's name while the
// setting asks for the connection name: the mark beside it already says which
// program is in front, and the connection returns when the agent exits.
func (state *State) tabLabel(workspace layoutcore.WorkspaceInfo) string {
	if name := state.agentTabName(workspace); name != "" {
		return name
	}
	if title := state.multiHostTabLabel(workspace); title != "" {
		return title
	}
	return state.tabBaseLabel(workspace)
}

// tabHostTitle is the connection list a split tab last showed and the names it
// was joined from. The tab strip asks for the label on every paint; comparing
// the names again allocates nothing, so the list is joined only when a pane is
// added, closed or switched to another connection.
type tabHostTitle struct {
	workspace layoutcore.WorkspaceID
	names     []string
	label     string
}

// tabHostKey says which connection a pane shows: a saved host, a local shell,
// or an unsaved connection by the address and protocol it dialed.
type tabHostKey struct {
	hostID     uint32
	localShell string
	address    string
	protocol   hostProtocol
}

// multiHostTabLabel names a split tab after its connections in pane order, one
// name per connection, while the setting asks for the connection name and the
// tab's stored title is Motty's own. Motty never renames a split tab, so that
// title soon names one connection of several, or none. A name the user gave
// the tab and a template's name stay; a temporary workspace's default name
// does not. Each connection shows its host's name, not a pane's numbered or
// renamed title. It returns "" for a tab with a single pane.
func (state *State) multiHostTabLabel(workspace layoutcore.WorkspaceInfo) string {
	if workspace.PaneCount <= 1 || !state.workspaceTitleAutomatic(workspace) || (state.tabTitleMode != tabTitleConnection && state.tabTitleMode != "") {
		return ""
	}
	var paneBuffer [layoutcore.MaxPanes]layoutcore.Pane
	panes := state.deck.Panes(workspace.ID, paneBuffer[:0])
	var keyBuffer [layoutcore.MaxPanes]tabHostKey
	var nameBuffer [layoutcore.MaxPanes]string
	keys, names := keyBuffer[:0], nameBuffer[:0]
	for _, pane := range panes {
		if pane.SessionID == 0 {
			continue
		}
		session, ok := state.sessionByIDPointer(uint32(pane.SessionID))
		if !ok {
			continue
		}
		key := tabHostKey{hostID: session.HostID}
		if session.HostID == localHostID {
			key.localShell = session.host.localShell
		} else if session.HostID == 0 {
			key.address, key.protocol = session.Address, session.dialedProtocol
		}
		name := session.host.Label
		if name == "" {
			name = session.Title
		}
		if name == "" {
			name = session.Address
		}
		if name == "" || slices.Contains(keys, key) {
			continue
		}
		keys, names = append(keys, key), append(names, name)
	}
	if len(names) == 0 {
		return ""
	}
	return state.joinTabHostTitles(workspace.ID, names)
}

// workspaceTitleAutomatic reports whether a tab's stored title is Motty's own:
// the user did not name the tab and it was not launched from a template (a
// managed workspace that is not temporary).
func (state *State) workspaceTitleAutomatic(workspace layoutcore.WorkspaceInfo) bool {
	_, temporary := state.temporaryWorkspaceLayouts[workspace.ID]
	return !workspace.Named && (temporary || !state.workspaceManaged(workspace.ID))
}

// joinTabHostTitles returns names joined with "|", reusing the label the tab
// last showed while the names are the same.
func (state *State) joinTabHostTitles(id layoutcore.WorkspaceID, names []string) string {
	index := slices.IndexFunc(state.tabHostTitles, func(entry tabHostTitle) bool { return entry.workspace == id })
	if index < 0 {
		state.tabHostTitles = append(state.tabHostTitles, tabHostTitle{workspace: id})
		index = len(state.tabHostTitles) - 1
	}
	entry := &state.tabHostTitles[index]
	if entry.label == "" || !slices.Equal(entry.names, names) {
		entry.names = append(entry.names[:0], names...)
		entry.label = strings.Join(entry.names, "|")
	}
	return entry.label
}

// pruneTabHostTitles forgets the labels of tabs that no longer exist.
func (state *State) pruneTabHostTitles() {
	state.tabHostTitles = slices.DeleteFunc(state.tabHostTitles, func(entry tabHostTitle) bool {
		return !slices.ContainsFunc(state.workspaceTabs, func(tab layoutcore.WorkspaceInfo) bool { return tab.ID == entry.workspace })
	})
}

// agentTabName is the coding agent a local tab shows in place of its connection
// name, or "" when the tab's own name stands: another tab-name source is
// selected, the user named the tab, or the pane in front is not a local agent.
func (state *State) agentTabName(workspace layoutcore.WorkspaceInfo) string {
	if (state.tabTitleMode != tabTitleConnection && state.tabTitleMode != "") || workspace.Named {
		return ""
	}
	session := state.tabSession(workspace)
	if session == nil || !session.isLocal() || session.agent == agentNone {
		return ""
	}
	return agentName(session.agent)
}

// tabBaseLabel is the name the tab-name setting gives the tab, without an agent
// passing through it. Renaming and saving start from this, so a transient agent
// never becomes the tab's own name.
func (state *State) tabBaseLabel(workspace layoutcore.WorkspaceInfo) string {
	if state.tabTitleMode == tabTitleConnection || state.tabTitleMode == "" || workspace.Named {
		return workspace.Title
	}
	session := state.tabSession(workspace)
	if session == nil || session.term == nil || session.term.screen == nil {
		return workspace.Title
	}
	if state.tabTitleMode == tabTitleDirectory {
		if directory := session.term.reportedDirectory.Path; directory != "" {
			home := session.term.reportedHome
			if home == "" && session.isLocal() {
				// Inspect the running connection, not a preference that may
				// have changed since this shell started.
				conn, local := session.conn.(*localConn)
				wsl := false
				if local {
					_, wsl = localshell.WSLDistro(conn.shell)
				}
				if !wsl {
					home, _ = os.UserHomeDir()
				}
			}
			return abbreviateTabDirectory(directory, home)
		}
		return workspace.Title
	}
	if reported := strings.TrimSpace(session.term.screen.Title()); reported != "" {
		return reported
	}
	return workspace.Title
}

// tabDirectory is the unabridged hover path, only when the label follows cwd.
func (state *State) tabDirectory(workspace layoutcore.WorkspaceInfo) string {
	if state.tabTitleMode != tabTitleDirectory || workspace.Named {
		return ""
	}
	if session := state.tabSession(workspace); session != nil && session.term != nil {
		return session.term.reportedDirectory.Path
	}
	return ""
}

func abbreviateTabDirectory(directory, home string) string {
	if home == "" {
		return directory
	}
	separator := "/"
	if strings.HasPrefix(home, `\\`) || len(home) >= 3 && home[1] == ':' && home[2] == '\\' {
		separator = `\`
	}
	if directory == home {
		return "~"
	}
	home = strings.TrimRight(home, separator)
	// Preserve roots; a root home still has a directory boundary.
	if home == "" {
		home = separator
	}
	if directory == home {
		return "~"
	}
	prefix := strings.TrimRight(home, separator) + separator
	if strings.HasPrefix(directory, prefix) {
		return "~" + separator + strings.TrimPrefix(directory, prefix)
	}
	return directory
}

// elideTabDirectory keeps whole trailing folders when possible, then the end
// of an oversized leaf name. It never changes the tab's identity or hover path.
func elideTabDirectory(directory string, fits func(string) bool) string {
	if fits(directory) {
		return directory
	}
	separator := '/'
	if strings.HasPrefix(directory, `\\`) || len(directory) >= 3 && directory[1] == ':' && directory[2] == '\\' || strings.HasPrefix(directory, `~\`) {
		separator = '\\'
	}
	leaf := 0
	for index, r := range directory {
		if r != separator {
			continue
		}
		leaf = index + 1
		if leaf < len(directory) {
			if candidate := "…" + directory[index:]; fits(candidate) {
				return candidate
			}
		}
	}
	if !fits("…") {
		return ""
	}
	runes := []rune(directory[leaf:])
	keep := 0
	for low, high := 1, len(runes); low <= high; {
		middle := (low + high) / 2
		if fits("…" + string(runes[len(runes)-middle:])) {
			keep, low = middle, middle+1
		} else {
			high = middle - 1
		}
	}
	return "…" + string(runes[len(runes)-keep:])
}

// tabSession returns the session behind the pane the tab snapshot currently
// represents. Tab labels and badges share this lookup so a pane activation
// updates both together.
func (state *State) tabSession(workspace layoutcore.WorkspaceInfo) *Session {
	pane, ok := state.deck.Pane(workspace.ID, workspace.ActivePane)
	if !ok || pane.SessionID == 0 {
		return nil
	}
	session, _ := state.sessionByIDPointer(uint32(pane.SessionID))
	return session
}
