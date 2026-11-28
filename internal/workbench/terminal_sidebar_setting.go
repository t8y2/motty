package workbench

import (
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	layoutcore "motty/internal/workspace"
)

type terminalSidebar uint8

const (
	terminalSidebarAI terminalSidebar = iota
	terminalSidebarNotes
	terminalSidebarMonitor
	terminalSidebarSFTP
	terminalSidebarCount
)

type terminalSidebarSpec struct {
	kind terminalSidebar
	key  string
	icon uint8
}

var terminalSidebarSpecs = [terminalSidebarCount]terminalSidebarSpec{
	{kind: terminalSidebarAI, key: "ai", icon: iconBot},
	{kind: terminalSidebarNotes, key: "notes", icon: iconNotebook},
	{kind: terminalSidebarMonitor, key: "monitor", icon: iconGauge},
	{kind: terminalSidebarSFTP, key: "sftp", icon: iconFolderOpen},
}

// terminalSidebarSet stores which sidebars open by default on new terminal
// workspaces. Its zero value means Off.
type terminalSidebarSet uint8

func (set terminalSidebarSet) has(kind terminalSidebar) bool {
	return kind < terminalSidebarCount && set&(terminalSidebarSet(1)<<kind) != 0
}

func (set terminalSidebarSet) set(kind terminalSidebar, on bool) terminalSidebarSet {
	if kind >= terminalSidebarCount {
		return set
	}
	if on {
		return set | (terminalSidebarSet(1) << kind)
	}
	return set &^ (terminalSidebarSet(1) << kind)
}

func terminalSidebarFromKey(key string) (terminalSidebar, bool) {
	for _, spec := range terminalSidebarSpecs {
		if spec.key == key {
			return spec.kind, true
		}
	}
	return 0, false
}

// saved encodes the current selection for persistence and sync. Off is written
// explicitly so a later load never falls back to the legacy SFTP auto-open flag.
func (set terminalSidebarSet) saved() []string {
	if set == 0 {
		return []string{"off"}
	}
	keys := make([]string, 0, terminalSidebarCount)
	for _, spec := range terminalSidebarSpecs {
		if set.has(spec.kind) {
			keys = append(keys, spec.key)
		}
	}
	return keys
}

func restoreTerminalSidebars(values []string, legacySFTP bool) terminalSidebarSet {
	if values == nil {
		if legacySFTP {
			return terminalSidebarSet(0).set(terminalSidebarSFTP, true)
		}
		return 0
	}
	var set terminalSidebarSet
	for _, value := range values {
		key := strings.TrimSpace(value)
		if key == "off" {
			return 0
		}
		if kind, ok := terminalSidebarFromKey(key); ok {
			set = set.set(kind, true)
		}
	}
	return set
}

var terminalSidebarHits = tree.Feature("terminal-sidebar-settings")

var (
	hitTerminalSidebarsOpen     = tree.ID(settingsHits, "terminal-sidebars-customize")
	hitTerminalSidebarsClose    = tree.ID(terminalSidebarHits, "close")
	hitTerminalSidebarsDismiss  = tree.ID(terminalSidebarHits, "dismiss")
	hitTerminalSidebarsClearAll = tree.ID(terminalSidebarHits, "clear-all")
)

type terminalSidebarSettingsUI struct {
	enabled [terminalSidebarCount]bool
}

func (state *State) terminalSidebarsSummary() string {
	m := state.messages
	var labels []string
	for _, spec := range terminalSidebarSpecs {
		if state.terminalSidebars.has(spec.kind) {
			labels = append(labels, m.SettingsTerminalSidebarChoices[spec.kind])
		}
	}
	if len(labels) == 0 {
		return m.SettingsTerminalSidebarsOff
	}
	return strings.Join(labels, m.SettingsStartupJoiner)
}

func (state *State) paintTerminalSidebarsSettingRow(page *settingsPage) {
	m := state.messages
	page.valueActionRow(
		m.SettingsTerminalSidebars,
		m.SettingsTerminalSidebarsDescription,
		state.terminalSidebarsSummary(),
		false,
		components.ButtonAction{
			ID:      hitTerminalSidebarsOpen,
			Label:   m.Toolbars.Customize,
			Variant: components.ButtonOutline,
		},
	)
}

func (state *State) openTerminalSidebarSettings() {
	state.terminalSidebarEditor = terminalSidebarSettingsUI{}
	state.modal = modalTerminalSidebarSettings
}

func (state *State) clickTerminalSidebarSettings(id gfx.ID) {
	switch id {
	case hitTerminalSidebarsClose, hitTerminalSidebarsDismiss:
		state.closeModal()
		return
	case hitTerminalSidebarsClearAll:
		if state.terminalSidebars != 0 {
			state.terminalSidebars = 0
			state.save()
		}
		return
	}
}

func (state *State) declareTerminalSidebarSettings(c ui.C) {
	editor, m, theme := &state.terminalSidebarEditor, state.messages, c.Theme()
	const (
		rowHeight = float32(56)
		rowGap    = float32(6)
	)
	rows := len(terminalSidebarSpecs)
	contentHeight := float32(rows)*rowHeight + float32(rows-1)*rowGap
	viewport := dialogViewport(c)
	bodyHeight := min(contentHeight, max(viewport.Height-250, 96))
	height := dialogContentHeight(c.Canvas(), *theme, viewport, 520, m.SettingsTerminalSidebarsHint, bodyHeight)
	dialog := ui.Dialog(c, ui.DialogSpec{
		Title: m.SettingsTerminalSidebars, Description: m.SettingsTerminalSidebarsHint, Width: 520, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitTerminalSidebarsDismiss, CloseID: hitTerminalSidebarsClose,
	})
	dialog.Body(func() {
		ui.Scroll(c).Fill().AlwaysScrollbars().Children(func() {
			ui.Column(c).FillWidth().Gap(rowGap).Children(func() {
				for _, spec := range terminalSidebarSpecs {
					label := m.SettingsTerminalSidebarChoices[spec.kind]
					note := m.SettingsTerminalSidebarNotes[spec.kind]
					editor.enabled[spec.kind] = state.terminalSidebars.has(spec.kind)
					ui.Row(c.KeyInt(int(spec.kind))).FillWidth().Height(rowHeight).Shrink(0).Items(ui.Center).Gap(10).PadSides(0, 12, 0, 12).
						Background(theme.Background).Border(1, theme.Border).Radius(theme.Metrics.RadiusControl).Children(func() {
						ui.Icon(c, lucideIcons[spec.icon]).Size(18, 18).Color(theme.Foreground).Shrink(0)
						ui.Column(c).Grow(1).Shrink(1).Children(func() {
							ui.Text(c, label).FontSize(theme.Metrics.FontSizeM).Weight(gfx.WeightMedium).Color(theme.Foreground).Ellipsis()
							ui.Text(c, note).FontSize(theme.Metrics.FontSizeS).Color(theme.MutedForeground).Ellipsis()
						})
						if toggle := ui.Switch(c, &editor.enabled[spec.kind], "").Label(label); toggle.Changed() {
							kind, on := spec.kind, editor.enabled[spec.kind]
							c.After(func() {
								state.terminalSidebars = state.terminalSidebars.set(kind, on)
								state.save()
							})
						}
					})
				}
			})
		})
	})
	dialog.Footer(func() {
		state.dialogActionFooter(c,
			components.ButtonAction{ID: hitTerminalSidebarsClearAll, Label: m.SettingsTerminalSidebarsTurnOff, Variant: components.ButtonOutline, Disabled: state.terminalSidebars == 0},
			components.ButtonAction{ID: hitTerminalSidebarsClose, Label: m.Toolbars.Close, Variant: components.ButtonSecondary},
		)
	})
}

// initializeTerminalSidebars applies the terminal startup sidebar defaults once
// when a workspace binds its initial terminal session. Existing workspaces,
// splits, reconnects, restored decks and remote desktop tabs are left untouched.
func (state *State) initializeTerminalSidebars(id layoutcore.WorkspaceID) {
	if state.terminalSidebarsInitialized[id] {
		return
	}
	pane, ok := state.deck.Pane(id, state.deck.ActivePane(id))
	if !ok {
		return
	}
	session, ok := state.sessionByIDPointer(uint32(pane.SessionID))
	if !ok || session == nil {
		return
	}
	if state.terminalSidebarsInitialized == nil {
		state.terminalSidebarsInitialized = make(map[layoutcore.WorkspaceID]bool)
	}
	state.terminalSidebarsInitialized[id] = true
	if session.host.isDesktop() {
		return
	}
	if state.terminalSidebars.has(terminalSidebarNotes) {
		state.noteSidebarFor(id).open = true
	}
	if state.terminalSidebars.has(terminalSidebarMonitor) && (session.isLocal() || session.hasServer()) {
		if context, ok := state.deck.Context(id); ok {
			context.MonitorOpen = true
			if state.monitorWidth > 0 && context.MonitorWidth <= 0 {
				context.MonitorWidth = state.monitorWidth
			}
			_ = state.deck.SetContext(id, context)
		}
	}
	if state.terminalSidebars.has(terminalSidebarAI) {
		aiOpen := true
		if state.monitorShown(id) && !state.monitorAndAICanCoexist(id, state.viewport) {
			aiOpen = false
		}
		if state.startupAIVisibility == nil {
			state.startupAIVisibility = make(map[layoutcore.WorkspaceID]bool)
		}
		state.startupAIVisibility[id] = aiOpen
	} else if state.monitorShown(id) && state.aiPanelVisibleFor(id) && !state.monitorAndAICanCoexist(id, state.viewport) {
		if state.startupAIVisibility == nil {
			state.startupAIVisibility = make(map[layoutcore.WorkspaceID]bool)
		}
		state.startupAIVisibility[id] = false
	}
}
