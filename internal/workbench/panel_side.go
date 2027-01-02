package workbench

import (
	"github.com/vivaui/viva/components"

	layoutcore "motty/internal/workspace"
)

// A panel beside the content stands on the edge the user docked it to (ADR
// 0036; dock_plan.go). The tool that opens it does not decide the edge: an icon
// is the panel's switch, wherever it sits. Files written while a panel followed
// its tool (ADR 0034) are migrated once, by reading where the tool stood.

// sidePanel is a panel a dock tool opens beside the content.
type sidePanel uint8

const (
	sidePanelHosts sidePanel = iota
	sidePanelFiles
	sidePanelMonitor
	sidePanelNotes
	sidePanelAssistant
	sidePanelMux
	sidePanelHistory
	sidePanelProcesses
	sidePanelContainers
	sidePanelSlurm
	sidePanelCount
)

func (panel sidePanel) isRemoteTool() bool {
	return panel == sidePanelProcesses || panel == sidePanelContainers || panel == sidePanelSlurm
}

// tool is the dock entry that opens the panel.
func (panel sidePanel) tool() (toolbarGroup, string) {
	switch panel {
	case sidePanelHosts:
		return toolbarWindow, "hosts"
	case sidePanelFiles:
		return toolbarTerminal, "files"
	case sidePanelMonitor:
		return toolbarTerminal, "resources"
	case sidePanelNotes:
		return toolbarTerminal, "notes"
	case sidePanelMux:
		return toolbarTerminal, "mux"
	case sidePanelHistory:
		return toolbarTerminal, "history"
	case sidePanelProcesses:
		return toolbarTerminal, "processes"
	case sidePanelSlurm:
		return toolbarTerminal, "slurm"
	case sidePanelContainers:
		return toolbarTerminal, "containers"
	}
	return toolbarWindow, "assistant"
}

// defaultEdge is the edge the panel takes until the user docks it elsewhere:
// hosts and files at the left; processes and containers at the bottom for wide
// tables; assistant, monitor, notes and mux at the right.
func (panel sidePanel) defaultEdge() components.DockEdge {
	switch panel {
	case sidePanelHosts, sidePanelFiles:
		return components.DockLeft
	case sidePanelProcesses, sidePanelContainers, sidePanelSlurm:
		return components.DockBottom
	}
	return components.DockRight
}

// leftByDefault is the side the panel takes until it is docked elsewhere.
func (panel sidePanel) leftByDefault() bool {
	return panel.defaultEdge() == components.DockLeft
}

// toolOnLeft reports whether the panel's tool stands in the left rail, which is
// where a panel opened before ADR 0036 followed it.
func (state *State) toolOnLeft(panel sidePanel) bool {
	group, key := panel.tool()
	if zone := state.toolbarDockZoneFor(group, key); toolbarDockVertical(zone) {
		return toolbarDockLeft(zone)
	}
	return panel.leftByDefault()
}

// migratePanelDocks docks the panels of a file from before they had edges of
// their own where they stood: beside their tools, except the files panel and the
// monitor of a file older than ADR 0034, which had sides of their own (the side
// of the active workspace is the one on screen, so it decides; the setting new
// workspaces took is the fallback). A file with none of that, a first start
// among them, has every panel at its default edge, and records nothing. It
// reports whether it docked anything, so the start saves the marker that keeps
// it from running again.
func (state *State) migratePanelDocks(saved savedState) bool {
	if saved.PanelDocks != nil {
		return false
	}
	legacy := saved.Toolbars != nil || saved.SFTPPanelSide != ""
	filesLeft, monitorLeft := saved.SFTPPanelSide != "right", false
	if deck := saved.Deck; deck != nil {
		for _, workspace := range deck.Workspaces {
			if workspace.ID != deck.ActiveWorkspace {
				continue
			}
			if workspace.Context.Kind != layoutcore.ContextNone {
				filesLeft = workspace.Context.Side != layoutcore.ContextRight
			}
			monitorLeft = workspace.Context.MonitorLeft
			legacy = legacy || workspace.Context.Side != layoutcore.ContextLeft || monitorLeft
		}
	}
	if !legacy {
		return false
	}
	own := saved.Toolbars == nil || !saved.Toolbars.PanelSides
	for panel := sidePanel(0); panel < sidePanelCount; panel++ {
		if panel.isRemoteTool() {
			continue
		}
		left := state.toolOnLeft(panel)
		switch {
		case own && panel == sidePanelFiles:
			left = filesLeft
		case own && panel == sidePanelMonitor:
			left = monitorLeft
		}
		edge := components.DockRight
		if left {
			edge = components.DockLeft
		}
		if left == panel.leftByDefault() {
			continue
		}
		state.panelDocks[panel] = panelDock{edge: edge, set: true}
	}
	return true
}
