package workbench

import (
	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/ui"
)

var (
	hitAISetMCPTransferChoose = tree.ID(aiSettingsHits, "ai-set-mcp-transfer-choose")
	hitAISetMCPTransferClear  = tree.ID(aiSettingsHits, "ai-set-mcp-transfer-clear")
)

func (state *State) chooseDesktopMCPTransferRoot() {
	m := state.messages.AISettings
	directory, err := state.options.OpenDirectory(app.OpenDirectoryOptions{Title: m.MCPTransferDirectory})
	if err != nil || directory == "" {
		return
	}
	roots, err := validateTransferRoots([]string{directory})
	if err != nil {
		state.ai.cfg.notice = state.aiScrub(err.Error(), "")
		return
	}
	state.aiPut(desktopTransferRootSetting, roots[0].configured)
}

func (state *State) paintDesktopMCPTransferRoot(page *settingsPage) {
	m := state.messages.AISettings
	root := state.ai.settings.mcpTransferRoot
	description := m.MCPTransferDirectoryDesc
	if root == "" {
		description += "\n" + m.AgentTransferNoneDesc
	} else {
		description += "\n" + root
	}
	page.mcpFrame("HTTP MCP · "+m.MCPTransferDirectory, description, state.pal.muted, func() {
		ui.Row().Gap(8).Children(func() {
			page.button(hitAISetMCPTransferChoose, m.MCPTransferDirectoryChoose, aiButtonOutline, false)
			if root != "" {
				page.button(hitAISetMCPTransferClear, m.AgentTransferRemove, aiButtonOutline, false)
			}
		})
	})
}
