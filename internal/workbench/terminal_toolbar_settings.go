package workbench

import (
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
)

type terminalToolbarPosition uint8

type terminalToolbarSize uint8

const (
	terminalToolbarSmall terminalToolbarSize = iota
	terminalToolbarMedium
	terminalToolbarLarge
)

func (size terminalToolbarSize) String() string {
	switch size {
	case terminalToolbarMedium:
		return "medium"
	case terminalToolbarLarge:
		return "large"
	default:
		return "small"
	}
}

func terminalToolbarSizeFromString(value string) terminalToolbarSize {
	switch strings.TrimSpace(value) {
	case "medium":
		return terminalToolbarMedium
	case "large":
		return terminalToolbarLarge
	default:
		return terminalToolbarSmall
	}
}

type terminalToolbarMetrics struct {
	railExtent, toolSize, gap, iconSize float32
}

func (state *State) terminalToolbarMetrics() terminalToolbarMetrics {
	switch state.terminalToolbarSize {
	case terminalToolbarMedium:
		return terminalToolbarMetrics{48, 40, 5, 20}
	case terminalToolbarLarge:
		return terminalToolbarMetrics{56, 48, 6, 24}
	default:
		return terminalToolbarMetrics{terminalToolRailExtent, terminalBarToolSize, terminalBarToolGap, 17}
	}
}

func (state *State) setTerminalToolbarSize(size terminalToolbarSize) bool {
	if state.terminalToolbarSize == size {
		return false
	}
	state.terminalToolbarSize = size
	state.applyTerminalToolbarSize()
	return true
}

// applyTerminalToolbarSize applies the size the page's choice already wrote.
func (state *State) applyTerminalToolbarSize() {
	state.toolbarDockChanged()
}

const (
	terminalToolbarRight terminalToolbarPosition = iota
	terminalToolbarLeft
	// terminalToolbarBottom stacks the files panel under the terminals: session
	// tools move to the top bar, file tools to the bottom strip, and the shared
	// files panel docks at DockBottom.
	terminalToolbarBottom
)

func (position terminalToolbarPosition) String() string {
	switch position {
	case terminalToolbarLeft:
		return "left"
	case terminalToolbarBottom:
		return "bottom"
	default:
		return "right"
	}
}

func terminalToolbarPositionFromString(value string) terminalToolbarPosition {
	switch strings.TrimSpace(value) {
	case "left":
		return terminalToolbarLeft
	case "bottom":
		return terminalToolbarBottom
	default:
		return terminalToolbarRight
	}
}

func (state *State) setTerminalToolbarPosition(position terminalToolbarPosition) bool {
	if state.terminalToolbarPosition == position {
		return false
	}
	state.terminalToolbarPosition = position
	state.applyTerminalToolbarPosition()
	return true
}

// applyTerminalToolbarPosition moves the terminal tools for the position the
// page's choice already wrote.
//
// Left/Right: session tools on that side rail and files-panel tools on the
// other, each keeping the upper/lower half they were in. Tools already in the
// top or bottom bar stay there, except files tools leaving Bottom mode, which
// return to the mirrored rail.
//
// Bottom: vertical session tools move to the top bar; files tools move to the
// bottom strip; the shared workspace files panel docks at the bottom. Direct
// manipulation can then redistribute single tools again.
func (state *State) applyTerminalToolbarPosition() {
	if state.toolbars.dock != nil {
		for i := range state.toolbars.dock {
			entry := &state.toolbars.dock[i]
			if entry.Group != toolbarTerminal {
				continue
			}
			if state.terminalToolbarPosition == terminalToolbarBottom {
				state.applyTerminalToolbarBottomZone(entry)
				continue
			}
			if filesSideTool(entry.Key) && toolbarDockAtBottom(entry.Zone) {
				entry.Zone = state.railToolbarDockZoneFor(entry.Group, entry.Key)
				continue
			}
			if !toolbarDockVertical(entry.Zone) {
				continue
			}
			lower := entry.Zone == toolbarDockSideBottom || entry.Zone == toolbarDockLeftBottom
			entry.Zone = state.railToolbarDockZoneFor(entry.Group, entry.Key)
			if lower && toolbarDockLeft(entry.Zone) {
				entry.Zone = toolbarDockLeftBottom
			} else if lower {
				entry.Zone = toolbarDockSideBottom
			}
		}
	}
	if state.terminalToolbarPosition == terminalToolbarBottom {
		// Dock the shared files panel at the bottom. Set the edge inline so
		// apply owns one fit/save cycle with its caller.
		dock := &state.panelDocks[sidePanelFiles]
		if !dock.set || dock.edge != components.DockBottom {
			dock.edge, dock.set = components.DockBottom, true
			state.chrome.geometry.valid = false
			state.dockDragPanel = 0
		}
	}
	state.toolbarDock.sideScroll = [4]float32{}
	state.resetTerminalToolRails()
	state.fitTerminals()
	state.fitSFTP(state.viewport)
}

// applyTerminalToolbarBottomZone places one terminal dock entry for Bottom:
// files tools on the bottom strip, other tools that were on a side rail on the
// top bar.
func (state *State) applyTerminalToolbarBottomZone(entry *toolbarDockEntry) {
	if filesSideTool(entry.Key) {
		lower := entry.Zone == toolbarDockSideBottom || entry.Zone == toolbarDockLeftBottom || entry.Zone == toolbarDockBottomRight
		if lower {
			entry.Zone = toolbarDockBottomRight
		} else {
			entry.Zone = toolbarDockBottom
		}
		return
	}
	if toolbarDockVertical(entry.Zone) {
		entry.Zone = toolbarDockTop
	}
}

func (state *State) resetTerminalToolRails() {
	for index := range state.sessions {
		terminal := state.sessions[index].term
		if terminal == nil {
			continue
		}
		terminal.railScroll = 0
		terminal.railViewport = gfx.Rect{}
		terminal.railBounds = gfx.Rect{}
		terminal.railContentExtent = 0
		terminal.railIDs = [maxBarTools]gfx.ID{}
		terminal.railEnabled = [maxBarTools]bool{}
		terminal.railCount = 0
	}
}
