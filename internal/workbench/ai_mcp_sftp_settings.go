package workbench

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/ui"
)

var (
	hitAISetMCPTransferChoose = tree.ID(aiSettingsHits, "ai-set-mcp-transfer-choose")
	hitAISetMCPTransferClear  = tree.ID(aiSettingsHits, "ai-set-mcp-transfer-clear")
	hitAISetMCPTransferEdit   = tree.ID(aiSettingsHits, "ai-set-mcp-transfer-edit")
)

// Localize only validation failures owned by Motty, not filesystem diagnostics.
func (state *State) transferRootErrorText(err error) string {
	if validation, ok := err.(*transferRootValidationError); ok {
		m := &state.messages.AISettings
		switch validation.reason {
		case transferRootNotAbsolute:
			return state.aiScrub(fmt.Sprintf(m.TransferPathAbsoluteFmt, validation.path), "")
		case transferRootNotDirectory:
			return state.aiScrub(fmt.Sprintf(m.TransferPathNotDirFmt, validation.path), "")
		}
	}
	return state.aiScrub(err.Error(), "")
}

// openMCPTransferRootForm keeps the spelling the user enters in settings. Only
// validation and the running services expand ~ on this computer.
func (state *State) openMCPTransferRootForm(title, value string, save func(*State, string) bool) {
	m := state.messages.AISettings
	form := state.openForm(formDialog{
		title: title, description: m.TransferPathDesc, submit: m.FormSave,
		run: func(state *State, form *formDialog) string {
			directory := strings.TrimSpace(form.value(0))
			if _, err := validateTransferRoots([]string{directory}); err != nil {
				return state.transferRootErrorText(err)
			}
			if !save(state, directory) {
				// The form owns this error. A corrected entry or cancellation
				// must not leave it on the settings page.
				notice := state.ai.cfg.notice
				state.ai.cfg.notice = ""
				return notice
			}
			return ""
		},
	}, formField{label: m.MCPTransferDirectory, placeholder: "~/Downloads"})
	form.set(0, value)
}

func (state *State) editDesktopMCPTransferRoot() {
	original := state.ai.settings.mcpTransferRoot
	state.openMCPTransferRootForm(state.messages.AISettings.MCPTransferDirectory, original, func(state *State, directory string) bool {
		if state.ai.settings.mcpTransferRoot != original {
			state.ai.cfg.notice = state.messages.AISettings.TransferPathChanged
			return false
		}
		return state.aiPut(desktopTransferRootSetting, directory)
	})
}

func (state *State) chooseDesktopMCPTransferRoot() {
	m := state.messages.AISettings
	directory, err := state.options.OpenDirectory(app.OpenDirectoryOptions{Title: m.MCPTransferDirectory})
	if err != nil || directory == "" {
		return
	}
	if _, err := validateTransferRoots([]string{directory}); err != nil {
		state.ai.cfg.notice = state.transferRootErrorText(err)
		return
	}
	// Keep the picker result's spelling in settings; validation above only
	// checks that the directory is usable on this computer.
	state.aiPut(desktopTransferRootSetting, directory)
}

func (state *State) paintDesktopMCPTransferRoot(page *settingsPage) {
	m := state.messages.AISettings
	root := state.ai.settings.mcpTransferRoot
	description := m.MCPTransferDirectoryDesc
	if root == "" {
		description += "\n" + m.MCPTransferDirectoryUnset
	} else {
		description += "\n" + root
	}
	page.mcpFrame(m.MCPTransferDirectory, description, state.pal.muted, func() {
		ui.Row().Gap(8).Children(func() {
			page.button(hitAISetMCPTransferChoose, m.MCPTransferDirectoryChoose, aiButtonOutline, false)
			label := m.TransferPathEnter
			if root != "" {
				label = m.ProviderEdit
			}
			page.button(hitAISetMCPTransferEdit, label, aiButtonOutline, false)
			if root != "" {
				page.button(hitAISetMCPTransferClear, m.AgentTransferRemove, aiButtonOutline, false)
			}
		})
	})
}
