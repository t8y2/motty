package workbench

import (
	"net/netip"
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
// In connection mode a local shell can temporarily show a foreground SSH
// destination or coding agent. The connection returns when the program exits.
func (state *State) tabLabel(workspace layoutcore.WorkspaceInfo) string {
	if name := state.foregroundTabName(workspace); name != "" {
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
		name := session.host.Label
		if session.HostID == localHostID {
			key.localShell = session.host.localShell
			if host := session.foreground.sshHost; host != "" {
				key.address, name = host, host
			}
		} else if session.HostID == 0 {
			key.address, key.protocol = session.Address, session.dialedProtocol
		}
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

// foregroundTabName leaves the stored name intact. A split tab lists each
// SSH destination in pane order, while an active agent keeps its own badge
// and title across the whole tab.
func (state *State) foregroundTabName(workspace layoutcore.WorkspaceInfo) string {
	if (state.tabTitleMode != tabTitleConnection && state.tabTitleMode != "") || workspace.Named {
		return ""
	}
	session := state.tabSession(workspace)
	if session != nil && session.term != nil && session.term.triggerTitle != "" {
		return ""
	}
	if session == nil || !session.isLocal() {
		return ""
	}
	if session.foreground.agent != agentNone {
		return agentName(session.foreground.agent)
	}
	if session.foreground.sshHost != "" && workspace.PaneCount == 1 && state.workspaceTitleAutomatic(workspace) {
		return session.foreground.sshHost
	}
	return ""
}

// Renaming and saving start from tabBaseLabel so a foreground program
// never becomes the tab's own name.
func (state *State) tabBaseLabel(workspace layoutcore.WorkspaceInfo) string {
	if !workspace.Named {
		if session := state.tabSession(workspace); session != nil && session.term != nil && session.term.triggerTitle != "" {
			return session.term.triggerTitle
		}
	}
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

// isTabIPLabel recognizes address labels with an optional user and port.
// A friendly name stays readable from the start, even on a host dialed by IP.
func isTabIPLabel(label string) bool {
	if !strings.ContainsAny(label, ".:") || strings.ContainsAny(label, " /\\") {
		return false
	}
	target, _, err := parseTargetFields([]string{label}, false, defaultPort)
	if err != nil {
		return false
	}
	_, err = netip.ParseAddr(target.host)
	return err == nil
}

// elideTabLabel keeps whole trailing folders when possible, then the end
// of an oversized leaf or address. The tab's full name stays unchanged.
func elideTabLabel(directory string, fits func(string) bool) string {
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

// workspacePreservesTitle reports whether a workspace owns a template or
// temporary workspace title that automatic pane-count rules must not overwrite.
func (state *State) workspacePreservesTitle(workspaceID layoutcore.WorkspaceID) bool {
	if state.workspaceManaged(workspaceID) {
		return true
	}
	_, temporary := state.temporaryWorkspaceLayouts[workspaceID]
	return temporary
}

// syncWorkspaceAutoTitle keeps an unmanaged tab's title and Named flag in sync
// with its pane count:
//   - managed and temporary workspaces keep their own title;
//   - multi-pane tabs without an explicit container name default to LabelCombinedTab;
//   - single-pane tabs follow their remaining session's title and customTitle flag
//     (or LabelNewTab when the pane is empty), except a user-named empty tab
//     keeps its name until a session is bound to it.
func (state *State) syncWorkspaceAutoTitle(workspaceID layoutcore.WorkspaceID) {
	if workspaceID == 0 || state.workspacePreservesTitle(workspaceID) {
		return
	}
	panes := state.deck.Panes(workspaceID, nil)
	switch len(panes) {
	case 0:
		return
	case 1:
		if state.deck.Named(workspaceID) && panes[0].SessionID == 0 {
			return
		}
		title := state.messages.LabelNewTab
		named := false
		if panes[0].SessionID != 0 {
			if session, ok := state.sessionByIDPointer(uint32(panes[0].SessionID)); ok && session.Title != "" {
				title = session.Title
				named = session.customTitle
			}
		}
		_ = state.deck.Rename(workspaceID, title)
		_ = state.deck.SetNamed(workspaceID, named)
	default:
		if state.deck.Named(workspaceID) {
			return
		}
		_ = state.deck.Rename(workspaceID, state.messages.LabelCombinedTab)
	}
}

// syncAllWorkspaceAutoTitles refreshes automatic titles for unmanaged tabs after a language change.
func (state *State) syncAllWorkspaceAutoTitles() {
	for _, workspace := range state.deck.Workspaces(nil) {
		state.syncWorkspaceAutoTitle(workspace.ID)
	}
}
