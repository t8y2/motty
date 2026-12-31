package workbench

import (
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var toolbarDockHits = tree.Feature("toolbar-dock")
var (
	hitToolbarDockDismiss     = tree.ID(toolbarDockHits, "dismiss")
	hitToolbarDockTop         = tree.ID(toolbarDockHits, "move-top")
	hitToolbarDockTopLeft     = tree.ID(toolbarDockHits, "move-top-left")
	hitToolbarDockSideTop     = tree.ID(toolbarDockHits, "move-side-top")
	hitToolbarDockSideBottom  = tree.ID(toolbarDockHits, "move-side-bottom")
	hitToolbarDockLeftTop     = tree.ID(toolbarDockHits, "move-left-top")
	hitToolbarDockLeftBottom  = tree.ID(toolbarDockHits, "move-left-bottom")
	hitToolbarDockBottom      = tree.ID(toolbarDockHits, "move-bottom")
	hitToolbarDockBottomRight = tree.ID(toolbarDockHits, "move-bottom-right")
	hitToolbarDockHide        = tree.ID(toolbarDockHits, "hide")
	hitToolbarDockCustomize   = tree.ID(toolbarDockHits, "customize")
	hitToolbarDockReset       = tree.ID(toolbarDockHits, "reset")
	hitToolbarDockMore        = tree.ID(toolbarDockHits, "more")
)

func (state *State) declareToolbarDockMenu() {
	dock, m := &state.toolbarDock, state.messages.Toolbars
	if !dock.menu || state.modal != modalNone {
		state.finishSchemePreview()
		return
	}
	if dock.menuTool == hitTheme && !dock.overflow {
		state.beginSchemePreview()
	} else {
		state.finishSchemePreview()
	}
	var rows menuRows
	sftp := !dock.overflow && sftpToolbarMenuSource(dock.menuTool)
	if dock.overflow {
		for _, group := range [...]*toolbarDockTopGroup{&dock.topLeft, &dock.topRight} {
			for _, tool := range group.tools[group.visible:] {
				label, disabled := tool.hint, tool.disabled
				if tool.id == hitToolbarLatency {
					// The overflow is a rare narrow-window fallback; format the reading
					// only when the menu is actually open.
					disabled = true
					if session, ok := state.terminalSideRailSession(); ok {
						if text, _, ok := state.latencyInfo(session); ok {
							label = text
						}
					}
				}
				rows.add(components.ContextMenuItem{ID: tool.id, Label: label, Icon: lucideIcons[tool.icon], Disabled: disabled})
			}
		}
		if state.borderless.enabled && state.terminalPage() {
			// The workspace's own tab strips are hidden with the rails.
			if state.deck.PaneMaximized(state.deck.ActiveWorkspace()) {
				for i, pane := range state.panes {
					rows.add(components.ContextMenuItem{ID: hitWorkspaceFocusTab.At(int(pane.ID)), Label: state.workspaceFocusTabLabel(i, pane).label, Kind: components.ContextMenuRadio, Selected: pane.Active})
				}
				rows.add(components.ContextMenuItem{ID: hitPaneMaximize, Label: state.messages.PaneRestore})
				rows.separate()
			} else if state.workspaceViewTabbed {
				for i, index := range state.workspacePaneTabIndices {
					rows.add(components.ContextMenuItem{ID: hitWorkspacePaneTabs.At(i), Label: state.workspacePaneTabLabel(index), Kind: components.ContextMenuRadio, Selected: index == state.workspacePaneTabActive})
				}
				rows.separate()
			}
			var buffer [maxBarTools]barTool
			for _, zone := range toolbarDockZones {
				if zone == toolbarDockTop || zone == toolbarDockTopLeft {
					continue
				}
				for _, tool := range state.toolbarDockTools(zone, &buffer) {
					if tool.id != hitToolbarLatency {
						rows.add(components.ContextMenuItem{ID: tool.id, Label: tool.hint, Icon: lucideIcons[tool.icon], Disabled: tool.disabled})
					}
				}
			}
		}
	} else if sftp {
		if _, ok := sftpToolbarSpec(dock.menuTool); ok {
			rows.add(components.ContextMenuItem{ID: hitToolbarDockHide, Label: m.Hide, Icon: lucideIcons[iconEyeOff]})
		}
	} else {
		// The theme button's menu lists terminal color schemes. A choice here
		// changes the terminal at once, so Settings does not have to cover it
		// while the colors are compared. The second line names the scheme the
		// look that is showing already wears.
		if dock.menuTool == hitTheme {
			tools := state.messages.Tools
			current := tools.SchemeDefault
			if index, ok := state.schemeIndexByID(state.activeScheme()); ok {
				_, current, _ = state.schemeAt(index)
			}
			rows.addSubmenu(components.ContextMenuItem{
				Label: tools.SchemeGroup, Description: current, Icon: lucideIcons[iconTerminal],
			}, func(menu *ui.MenuItems) { state.declareToolbarSchemeMenu(menu) })
			rows.separate()
		}
		rows.add(components.ContextMenuItem{ID: hitToolbarDockTopLeft, Label: m.MoveTopLeft, Icon: lucideIcons[iconRows2]})
		rows.add(components.ContextMenuItem{ID: hitToolbarDockTop, Label: m.MoveTop, Icon: lucideIcons[iconRows2]})
		rows.add(components.ContextMenuItem{ID: hitToolbarDockLeftTop, Label: m.MoveLeftTop, Icon: lucideIcons[iconArrowUp]})
		rows.add(components.ContextMenuItem{ID: hitToolbarDockLeftBottom, Label: m.MoveLeftBottom, Icon: lucideIcons[iconChevronDown]})
		rows.add(components.ContextMenuItem{ID: hitToolbarDockSideTop, Label: m.MoveSideTop, Icon: lucideIcons[iconArrowUp]})
		rows.add(components.ContextMenuItem{ID: hitToolbarDockSideBottom, Label: m.MoveSideBottom, Icon: lucideIcons[iconChevronDown]})
		rows.add(components.ContextMenuItem{ID: hitToolbarDockBottom, Label: m.MoveBottom, Icon: lucideIcons[iconRows2]})
		rows.add(components.ContextMenuItem{ID: hitToolbarDockBottomRight, Label: m.MoveBottomRight, Icon: lucideIcons[iconRows2]})
		rows.separate()
		rows.add(components.ContextMenuItem{ID: hitToolbarDockHide, Label: m.Hide, Icon: lucideIcons[iconEyeOff]})
	}
	if !state.terminalOnly && !(dock.overflow && state.borderlessActive()) {
		rows.separate()
		rows.add(components.ContextMenuItem{ID: hitToolbarDockCustomize, Label: m.Customize, Icon: lucideIcons[iconSliders]})
		rows.add(components.ContextMenuItem{ID: hitToolbarDockReset, Label: m.ResetLayout, Icon: lucideIcons[iconRefresh]})
	}
	state.declareRowsMenu(&dock.menu, dock.menuAt, hitToolbarDockDismiss, &rows, state.chooseToolbarDockMenu)
	state.followSchemePreview()
}

// clickToolbarDockMenu opens the overflow menu from the More button.
func (state *State) clickToolbarDockMenu(id gfx.ID) bool {
	dock := &state.toolbarDock
	if id != hitToolbarDockMore || dock.menu {
		return false
	}
	dock.menu, dock.overflow = true, true
	dock.menuAt = gfx.Point{X: max(state.viewport.Width-200, 0), Y: windowBarHeight}
	return true
}

// chooseToolbarDockMenu runs a choice of the menu, which closed with it.
func (state *State) chooseToolbarDockMenu(id gfx.ID) {
	dock := &state.toolbarDock
	source := dock.menuTool
	sftp := !dock.overflow && sftpToolbarMenuSource(source)
	switch id {
	case hitToolbarDockTopLeft:
		state.moveToolbarDockTool(source, toolbarDockTopLeft, gfx.ID{}, false)
	case hitToolbarDockTop:
		state.moveToolbarDockTool(source, toolbarDockTop, gfx.ID{}, false)
	case hitToolbarDockSideTop:
		state.moveToolbarDockTool(source, toolbarDockSideTop, gfx.ID{}, false)
	case hitToolbarDockSideBottom:
		state.moveToolbarDockTool(source, toolbarDockSideBottom, gfx.ID{}, false)
	case hitToolbarDockLeftTop:
		state.moveToolbarDockTool(source, toolbarDockLeftTop, gfx.ID{}, false)
	case hitToolbarDockLeftBottom:
		state.moveToolbarDockTool(source, toolbarDockLeftBottom, gfx.ID{}, false)
	case hitToolbarDockBottom:
		state.moveToolbarDockTool(source, toolbarDockBottom, gfx.ID{}, false)
	case hitToolbarDockBottomRight:
		state.moveToolbarDockTool(source, toolbarDockBottomRight, gfx.ID{}, false)
	case hitToolbarDockHide:
		entry, ok := toolbarDockIdentity(source)
		if sftp {
			if spec, found := sftpToolbarSpec(source); found {
				entry, ok = toolbarDockEntry{Group: toolbarSFTP, Key: spec.key}, true
			}
		}
		if ok {
			for i := range state.toolbars.customize(entry.Group) {
				if state.toolbars.layouts[entry.Group][i].Key == entry.Key {
					state.toolbars.layouts[entry.Group][i].Enabled = false
				}
			}
			// Hiding the readout means turning off the preference that owns it.
			if entry.Group == toolbarTerminal && entry.Key == "latency" {
				state.terminalShowLatency = false
			}
			state.toolbarDockChanged()
		}
	case hitToolbarDockCustomize:
		if state.terminalOnly {
			break
		}
		group := toolbarWindow
		if sftp {
			group = toolbarSFTP
		} else if entry, ok := toolbarDockIdentity(source); ok && !dock.overflow {
			group = entry.Group
		}
		state.openToolbarSettings(group)
	case hitToolbarDockReset:
		if state.terminalOnly {
			break
		}
		if sftp {
			state.toolbars.layouts[toolbarSFTP] = nil
			state.toolbarDockChanged()
			break
		}
		state.toolbars.dock = nil
		state.toolbars.layouts[toolbarWindow], state.toolbars.layouts[toolbarTerminal] = nil, nil
		state.enableNavigationForHiddenSidebar()
		state.terminalToolbarSize = terminalToolbarSmall
		state.toolbarDockChanged()
	default:
		if dock.overflow {
			state.click(id, true)
		}
	}
}
