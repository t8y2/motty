package workbench

import (
	"slices"

	"github.com/vivaui/viva/gfx"
)

type toolbarGroup uint8

const (
	toolbarWindow toolbarGroup = iota
	toolbarTerminal
	toolbarSFTP
)

type toolbarEntry struct {
	Key     string `json:"key"`
	Enabled bool   `json:"enabled"`
}
type toolbarSpec struct {
	key  string
	id   gfx.ID
	icon uint8
}

// Catalog order is visual left-to-right, including entries which only become
// available in a particular connection/split/local-files context.
var toolbarCatalog = [3][]toolbarSpec{
	toolbarWindow: {
		{"transfers", hitTransferCenter, iconTransfer}, {"hosts", hitHostsPanel, iconDirectoryTree}, {"assistant", hitAIToggle, iconBot},
		{"local-terminal", hitWindowLocalTerminal, iconTerminal}, {"terminal-only", hitTerminalOnlyToggle, iconSquareTerminal},
		{"commands", hitCommandPalette, iconSearch},
		{"theme", hitTheme, iconMoon}, {"github", hitGitHub, iconGitHub},
		{"app-navigation", hitAppNavigation, iconPanelsTopLeft}, {"settings", hitWindowSettings, iconSettings},
	},
	toolbarTerminal: {
		// Latency is a status readout, not an action: it shares the Settings >
		// Show latency switch and only its dock position and order are saved here.
		{"latency", hitToolbarLatency, iconLatency},
		{"notes", hitNotesPanel, iconNotebook},
		{"switch-connection", hitSwitchConnection, iconSwitchConnection},
		{"close-pane", hitPaneClose, iconClose}, {"broadcast", hitBroadcast, iconRadio},
		{"snippets", hitTerminalSnippets, iconSnippets}, {"command-input", hitComposeToggle, iconFilePen},
		{"split-horizontal", hitPaneSplitHorizontal, iconColumns2}, {"split-vertical", hitPaneSplitVertical, iconRows2},
		{"record", hitTerminalRecord, iconRecord}, {"export-recording", hitTerminalRecordingExport, iconFilm},
		{"save-output", hitTerminalSaveOutput, iconSave},
		{"encoding", hitTerminalEncoding, iconTerminalEncoding},
		{"export-log", hitConnExport, iconFileDown}, {"resources", hitRemoteStats, iconGauge},
		{"files", hitSFTPOpen, iconFolderOpen}, {"screen-mirror", hitADBMirror, iconDesktop}, {"local-proxy", hitLocalProxyOpen, iconLocalProxy},
		{"file-transfer", hitSFTPDetach, iconSFTPTransfer},
		{"containers", hitContainerToolsOpen, iconDocker},
		{"processes", hitProcessToolsOpen, iconProcess},
		{"slurm", hitSlurmToggle, iconHosts},
		{"remote-logs", hitServerLogs, iconFileClock},
		{"mux", hitMuxToggle, iconPanelsTopLeft}, {"history", hitHistoryOpen, iconHistory},
		// Last, so that a rail that was just full folds this away and not a tool
		// people already find there.
		{"port-forwarding", hitForwardMenu, iconPortForwards},
	},
	toolbarSFTP: {
		{"upload-file", hitSFTPUpload, iconSFTPUpload}, {"upload-folder", hitSFTPUploadDirectory, iconSFTPUploadDirectory},
		{"new-file", hitSFTPNewFile, iconSFTPNewFile}, {"new-folder", hitSFTPNewDirectory, iconSFTPNewDirectory}, {"new-link", hitSFTPNewLink, iconLink},
		{"local-remote", hitSFTPPaneToggle, iconHosts}, {"refresh", hitSFTPRefresh, iconRefresh},
		{"follow-folder", hitSFTPFollowToggle, iconFollowFolder},
		{"locate-from-terminal", hitSFTPLocateFromTerminal, iconLocateFromTerminal},
		{"locate-terminal", hitSFTPLocateTerminal, iconTerminal},
	},
}

// toolbarDefaultEnabled reports the untouched visibility of one entry. The
// latency readout has its own switch under Settings > Show latency, so an
// untouched layout keeps it out of the rail instead of turning it on.
func toolbarDefaultEnabled(group toolbarGroup, key string) bool {
	return !(group == toolbarTerminal && key == "latency" || group == toolbarWindow && key == "app-navigation")
}

var toolbarDefaults = func() (defaults [3][]toolbarEntry) {
	for group, catalog := range toolbarCatalog {
		for _, spec := range catalog {
			defaults[group] = append(defaults[group], toolbarEntry{Key: spec.key, Enabled: toolbarDefaultEnabled(toolbarGroup(group), spec.key)})
		}
	}
	return
}()

type toolbarPreferences struct {
	layouts [3][]toolbarEntry
	dock    []toolbarDockEntry
	// panelSides is set once the tools are known to stand where the panels
	// are: a file this build or a later one wrote, or one migratePanelSides
	// has moved the tools of.
	panelSides                  bool
	summary                     [3]string
	summaryCounts, summarySizes [3]int
	summaryFormat               string
}
type savedToolbars struct {
	Window   []toolbarEntry     `json:"window,omitempty"`
	Terminal []toolbarEntry     `json:"terminal,omitempty"`
	SFTP     []toolbarEntry     `json:"sftp,omitempty"`
	Dock     []toolbarDockEntry `json:"dock,omitempty"`
	Position string             `json:"position,omitempty"`
	Size     string             `json:"size,omitempty"`
	// PanelSides marks tools placed by a build whose panels open beside them.
	// Every such build writes it, so a record without it is from before, and
	// is migrated once (migratePanelSides); it travels with the tools' places,
	// so no device moves them a second time.
	PanelSides bool `json:"panel_sides,omitempty"`
}

func (prefs *toolbarPreferences) entries(group toolbarGroup) []toolbarEntry {
	if prefs.layouts[group] == nil {
		return toolbarDefaults[group]
	}
	return prefs.layouts[group]
}

// The upload dropdown already contains folder upload. The standalone
// folder action and its saved switch are available when the dropdown is off.
func (state *State) toolbarEntryAvailable(group toolbarGroup, id gfx.ID) bool {
	return group != toolbarSFTP || id != hitSFTPUploadDirectory || !state.toolbars.entryEnabled(toolbarSFTP, hitSFTPUpload)
}

func (state *State) toolbarVisible(group toolbarGroup, id gfx.ID) bool {
	if !state.toolbarEntryAvailable(group, id) {
		return false
	}
	if state.elevated && elevatedHidesTool(id) {
		return false
	}
	// The terminal-only window has no tool rails, and of the window bar's tools
	// keeps only the way to the settings. The layouts themselves are untouched.
	if state.terminalOnly && (group == toolbarTerminal || group == toolbarWindow && !terminalOnlyWindowTool(id)) {
		return false
	}
	// The latency badge belongs to the Show latency preference, not to the
	// layout: a saved entry can be stale, and RDP desktops share the switch.
	if group == toolbarTerminal && id == hitToolbarLatency {
		return state.terminalShowLatency
	}
	if group == toolbarWindow && id == hitAppNavigation && state.sessionNavigationFolded() {
		return true
	}
	return state.toolbars.entryEnabled(group, id)
}

func (prefs *toolbarPreferences) entryEnabled(group toolbarGroup, id gfx.ID) bool {
	for _, entry := range prefs.entries(group) {
		if spec, ok := toolbarSpecFor(group, entry.Key); ok && spec.id == id {
			return entry.Enabled
		}
	}
	return false
}

// syncLatencyToolbarEntry keeps the saved toolbar entry's switch equal to the
// Show latency preference. A layout that was never created stays nil.
func (state *State) syncLatencyToolbarEntry() {
	entries := state.toolbars.layouts[toolbarTerminal]
	for index := range entries {
		if entries[index].Key == "latency" {
			entries[index].Enabled = state.terminalShowLatency
		}
	}
}

// windowBarButtons counts the top dock's slots, including its overflow entry.
// The tab strip gives back space as tools move to another dock.
func (state *State) windowBarButtons() int {
	dock := &state.toolbarDock
	count := dock.topLeft.visible + dock.topRight.visible
	if dock.topOverflow {
		count++
	}
	return count
}

func normalizeToolbar(group toolbarGroup, entries []toolbarEntry) []toolbarEntry {
	if entries == nil {
		return nil
	}
	result := make([]toolbarEntry, 0, len(toolbarCatalog[group]))
	for _, entry := range entries {
		// Migrate legacy combined "remote-tools" key into separate containers
		// and processes entries, preserving the user's enabled preference.
		if group == toolbarTerminal && entry.Key == "remote-tools" {
			for _, migratedKey := range [2]string{"containers", "processes"} {
				if !slices.ContainsFunc(result, func(other toolbarEntry) bool { return other.Key == migratedKey }) {
					result = append(result, toolbarEntry{Key: migratedKey, Enabled: entry.Enabled})
				}
			}
			continue
		}
		if _, ok := toolbarSpecFor(group, entry.Key); !ok {
			continue
		}
		if slices.ContainsFunc(result, func(other toolbarEntry) bool { return other.Key == entry.Key }) {
			continue
		}
		result = append(result, entry)
	}
	// The latency readout used to be pinned above the action rail. A layout saved
	// before it became an entry keeps that place instead of appending the new
	// entry below every action.
	if group == toolbarTerminal && !slices.ContainsFunc(result, func(entry toolbarEntry) bool { return entry.Key == "latency" }) {
		result = slices.Insert(result, 0, toolbarEntry{Key: "latency", Enabled: toolbarDefaultEnabled(group, "latency")})
	}
	// New entries become available after an upgrade, beside the entry the
	// catalog puts them after; existing hidden entries remain hidden.
	// Unknown/duplicate IDs cannot create phantom controls.
	for index, entry := range toolbarDefaults[group] {
		if slices.ContainsFunc(result, func(other toolbarEntry) bool { return other.Key == entry.Key }) {
			continue
		}
		at := len(result)
		if group == toolbarWindow && entry.Key == "app-navigation" {
			if found := slices.IndexFunc(result, func(other toolbarEntry) bool { return other.Key == "settings" }); found >= 0 {
				at = found
			}
		} else if index > 0 {
			previous := toolbarDefaults[group][index-1].Key
			if found := slices.IndexFunc(result, func(other toolbarEntry) bool { return other.Key == previous }); found >= 0 {
				at = found + 1
			}
		}
		result = slices.Insert(result, at, entry)
	}
	return result
}

func toolbarSpecFor(group toolbarGroup, key string) (toolbarSpec, bool) {
	for _, spec := range toolbarCatalog[group] {
		if spec.key == key {
			return spec, true
		}
	}
	return toolbarSpec{}, false
}

func (prefs *toolbarPreferences) restore(saved *savedToolbars) {
	*prefs = toolbarPreferences{}
	if saved == nil {
		return
	}
	prefs.layouts[toolbarWindow] = normalizeToolbar(toolbarWindow, saved.Window)
	prefs.layouts[toolbarTerminal] = normalizeToolbar(toolbarTerminal, saved.Terminal)
	prefs.layouts[toolbarSFTP] = normalizeToolbar(toolbarSFTP, saved.SFTP)
	prefs.restoreDock(saved.Dock)
	prefs.panelSides = saved.PanelSides
}

func (prefs *toolbarPreferences) snapshot() *savedToolbars {
	if prefs.layouts[0] == nil && prefs.layouts[1] == nil && prefs.layouts[2] == nil && prefs.dock == nil {
		return nil
	}
	return &savedToolbars{
		Window: slices.Clone(prefs.layouts[0]), Terminal: slices.Clone(prefs.layouts[1]), SFTP: slices.Clone(prefs.layouts[2]), Dock: slices.Clone(prefs.dock),
		PanelSides: true,
	}
}

// Keep layout and placement in one shared record. An explicit default layout
// records a reset; the pristine-state guard leaves untouched defaults out of sync.
func (prefs *toolbarPreferences) sharedSnapshot(position terminalToolbarPosition, size terminalToolbarSize) *savedToolbars {
	saved := prefs.snapshot()
	if saved == nil {
		saved = &savedToolbars{PanelSides: true}
	}
	saved.Position, saved.Size = position.String(), size.String()
	return saved
}

func (prefs *toolbarPreferences) customize(group toolbarGroup) []toolbarEntry {
	if prefs.layouts[group] == nil {
		prefs.layouts[group] = slices.Clone(toolbarDefaults[group])
	}
	return prefs.layouts[group]
}

func (state *State) toolbarLabel(id gfx.ID) string {
	m := state.messages
	switch id {
	case hitTransferCenter:
		return m.Transfers.Title
	case hitHostsPanel:
		return m.HostsPanel.Toggle
	case hitHistoryOpen:
		return m.History.Title
	case hitAIToggle:
		return m.AIPanel.ToggleTip
	case hitWindowLocalTerminal:
		return m.LocalTerminal
	case hitCommandPalette:
		return m.CommandPaletteTitle
	case hitTheme:
		return m.SettingsAppearance
	case hitGitHub:
		return m.LabelGitHub
	case hitAppNavigation:
		return m.ShowAppNavigation
	case hitWindowSettings:
		return m.NavSettings
	case hitTerminalOnlyToggle:
		return m.SettingsInterfaceTerminalOnly
	case hitBroadcast:
		return m.Tools.BroadcastTip
	case hitTerminalSnippets:
		return m.Tools.SnippetTip
	case hitComposeToggle:
		return m.Tools.CommandInput
	case hitPaneSplitHorizontal:
		return m.PaneSplitHorizontal
	case hitPaneSplitVertical:
		return m.PaneSplitVertical
	case hitPaneClose:
		return m.PaneClose
	case hitSwitchConnection:
		return m.SwitchConnection
	case hitRemoteStats:
		return m.TipStatsStart
	case hitRemoteToolsOpen:
		return m.Tools.RemoteMenu
	case hitContainerToolsOpen:
		return m.Tools.RemoteContainersMenu
	case hitToolbarLatency:
		return m.Tools.LatencyRow
	case hitProcessToolsOpen:
		return m.Tools.RemoteProcessesMenu
	case hitSlurmToggle:
		return "Slurm"
	case hitServerLogs:
		return m.RemoteLogs.Title
	case hitNotesPanel:
		return state.noteText("Notes", "笔记", "Заметки")
	case hitMuxToggle:
		return m.Mux.Title
	case hitTerminalRecord:
		return m.TipRecordStart
	case hitTerminalSaveOutput:
		return m.Tools.MenuSaveOutput
	case hitTerminalEncoding:
		return m.Tools.MenuEncoding
	case hitTerminalRecordingExport:
		return m.RecordingExport
	case hitConnExport:
		return m.ConnExportLog
	case hitSFTPOpen:
		return m.TipFiles
	case hitADBMirror:
		return m.Tools.ADBMirror
	case hitLocalProxyOpen:
		return m.LocalProxy.Title
	case hitSFTPDetach:
		return m.SFTPWindow.Open
	case hitForwardMenu:
		return m.ForwardTitle
	case hitSFTPUpload:
		return m.SFTPUpload
	case hitSFTPUploadDirectory:
		return m.SFTPUploadDirectory
	case hitSFTPNewFile:
		return m.SFTPNewFile
	case hitSFTPNewDirectory:
		return m.SFTPNewDirectory
	case hitSFTPNewLink:
		return m.Tools.TipNewLink
	case hitSFTPPaneToggle:
		return m.Toolbars.LocalRemote
	case hitSFTPRefresh:
		return m.SFTPRefresh
	case hitSFTPFollowToggle:
		return m.Tools.FilesFollow
	case hitSFTPLocateFromTerminal:
		return m.Tools.FilesLocateFromTerminal
	case hitSFTPLocateTerminal:
		return m.Tools.FilesLocateTerminal
	}
	return ""
}

func (state *State) orderToolbarTools(group toolbarGroup, tools []barTool, reverse bool) []barTool {
	var original [maxBarTools]barTool
	copy(original[:], tools)
	count := len(tools)
	tools = tools[:0]
	entries := state.toolbars.entries(group)
	for pos := range entries {
		i := pos
		if reverse {
			i = len(entries) - 1 - pos
		}
		spec, ok := toolbarSpecFor(group, entries[i].Key)
		if !ok || !state.toolbarVisible(group, spec.id) {
			continue
		}
		for j := 0; j < count; j++ {
			if original[j].id == spec.id {
				tools = append(tools, original[j])
				break
			}
		}
	}
	return tools
}
