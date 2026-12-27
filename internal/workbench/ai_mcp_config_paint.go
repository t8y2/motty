package workbench

import (
	"fmt"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/ai/gate"
	"motty/internal/i18n"
)

// Keep explanations and actions readable when the settings navigation leaves
// too little room for a two-column row. The words are plain text and never flip
// a switch.
func (page *settingsPage) mcpFrame(label, description string, color gfx.Color, control func()) {
	page.separator()

	if page.width >= 500 {
		row := ui.Row().FillWidth().MinHeight(settingsRowHeight).Pad(18).Gap(24).Items(ui.Center)
		page.matchAnchor(label, row, 0)
		row.Children(func() {
			ui.Column().Grow(1).Gap(2).Children(func() {
				ui.Text(label).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(page.state.pal.text)
				ui.Wrap(description).FontSize(metrics.FontSizeS).LineHeight(18).Color(color)
			})
			ui.Row().Shrink(0).Children(control)
		})
		return
	}
	column := ui.Column().Pad(18).Gap(10)
	page.matchAnchor(label, column, 0)
	column.Children(func() {
		ui.Column().Gap(2).Children(func() {
			ui.Text(label).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(page.state.pal.text)
			ui.Wrap(description).FontSize(metrics.FontSizeS).LineHeight(18).Color(color)
		})
		ui.Row().Children(control)
	})
}

func (page *settingsPage) mcpAgentHostsFrame(controlWidth float32) {
	state, m := page.state, page.state.messages.AISettings
	hostMode := state.effectiveAgentHostMode()
	labels := state.agentHostLabels()
	description := m.AgentHostsNoneDesc
	if len(labels) > 0 {
		description = fmt.Sprintf(m.AgentHostsCountFmt, len(labels))
	}
	control := func() {
		ui.Row().Gap(8).Items(ui.Center).Children(func() {
			page.button(hitAISetAgentHostsView, m.AgentHostsSelect, aiButtonOutline, state.sshHostCount() == 0)
			choice := ui.Choice(&hostMode, agentHostModeChoices[:], state.agentHostModeLabel).Width(controlWidth)
			if choice.Changed() {
				state.applyAgentHostMode(hostMode)
				return
			}
			// Re-apply the effective mode when the selected option is clicked again,
			// so the stored mode and the permissions cannot drift apart.
			if _, clicked := choice.ChosenIndex(); clicked {
				state.applyAgentHostMode(state.effectiveAgentHostMode())
			}
		})
	}
	page.mcpFrame(m.AgentHosts, description, state.pal.muted, control)
}

func (page *settingsPage) mcpHostTerminals(httpReady bool) {
	state := page.state
	m, settings := state.messages.AISettings, state.ai.settings
	hosts := len(state.agentHostLabels())
	status := func(label string, mode gate.Mode, ready bool) {
		value, color := m.MCPHostToolsOn, state.pal.success
		switch {
		case !ready:
			value, color = m.MCPNotRunning, state.pal.muted
		case mode != gate.ModeAllowAll:
			value, color = m.MCPHostToolsNeedFull, state.pal.muted
		case hosts == 0:
			value, color = m.MCPHostToolsNoHosts, state.pal.muted
		}
		ui.Row().Gap(8).Items(ui.Center).Children(func() {
			ui.Text(label).FontSize(metrics.FontSizeS).Color(state.pal.text)
			ui.Text(value).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(color)
		})
	}
	page.mcpFrame(m.MCPHostTerminals, m.MCPHostTerminalsDesc, state.pal.muted, func() {
		ui.Column().Gap(6).Children(func() {
			status("HTTP", settings.mcpMode, httpReady)
			status("stdio", settings.agentMode, true)
		})
	})
}

func (page *settingsPage) mcpCopyButton(id gfx.ID, label string, disabled bool) {
	state, m := page.state, page.state.messages.AISettings
	if state.ai.cfg.copyTarget == id {
		switch state.ai.cfg.copied {
		case aiCopyDone:
			label = m.MCPCopied
		case aiCopyFailed:
			label = m.MCPCopyFailed
		}
	}
	page.button(id, label, aiButtonOutline, disabled)
}

// aiMCPPreviewFormat names what the configuration preview holds: a command to
// run in a terminal, or the body of a file to paste.
func aiMCPPreviewFormat(client aiMCPClient, m i18n.AISettingsMessages) string {
	switch client {
	case aiMCPClaude, aiMCPCodeBuddy:
		return m.MCPCommand
	case aiMCPCodex:
		return "TOML"
	case aiMCPDeepSeek:
		return "YAML"
	}
	return "JSON"
}

func (state *State) paintAIMCPConfig(page *settingsPage, endpoint string, previewReady, copyReady bool) {
	m, cfg := state.messages.AISettings, &state.ai.cfg
	hint := m.MCPClaudeHint
	switch cfg.mcpClient {
	case aiMCPCursor:
		hint = m.MCPCursorHint
	case aiMCPCodex:
		hint = m.MCPCodexHint
	case aiMCPCodeBuddy:
		hint = m.MCPCodeBuddyHint
	case aiMCPZCode:
		hint = m.MCPZCodeHint
	case aiMCPTrae:
		hint = m.MCPTraeHint
	case aiMCPVSCode:
		hint = m.MCPVSCodeHint
	case aiMCPWindsurf:
		hint = m.MCPWindsurfHint
	case aiMCPDeepSeek:
		hint = m.MCPDeepSeekHint
	case aiMCPOpenCode:
		hint = m.MCPOpenCodeHint
	case aiMCPCherry:
		hint = m.MCPCherryHint
	case aiMCPQoder:
		hint = m.MCPQoderHint
	case aiMCPWorkBuddy:
		hint = m.MCPWorkBuddyHint
	case aiMCPPi:
		hint = m.MCPPiHint
	case aiMCPAntigravity:
		hint = m.MCPAntigravityHint
	}
	if previewReady && !state.aiMCPConfigPreviewCopyReady() {
		hint += "\n" + m.MCPRemoteNamedTokenNote
	}
	preview := endpoint // The off / not-running state, not a runnable example.
	if previewReady {
		token := "********"
		if !state.aiMCPConfigPreviewCopyReady() {
			token = "NAMED_CLIENT_TOKEN"
		}
		preview = aiMCPConfig(cfg.mcpClient, state.aiMCPConfigPreviewURL(), token, false)
	}
	footer := m.MCPPreviewHint
	if previewReady && !state.aiMCPConfigPreviewCopyReady() {
		footer += "\n" + m.MCPNamedClientPreviewHint
	}
	page.separator()
	state.paintMCPConfigBlock(page, aiMCPConfigView{
		title: m.MCPConfig, description: m.MCPConfigDesc, hint: hint, footer: footer,
		client: &cfg.mcpClient, copyID: hitAISetMCPCopy,
		previewReady: previewReady, copyReady: previewReady && copyReady, preview: preview, lines: &cfg.mcpPreviewLines,
	})
}

type aiMCPConfigView struct {
	title, description, hint, footer, preview string
	client                                    *aiMCPClient
	agent                                     bool
	copyID                                    gfx.ID
	previewReady, copyReady                   bool
	lines                                     *[]string
}

func (state *State) paintMCPConfigBlock(page *settingsPage, view aiMCPConfigView) {
	pal, m := state.pal, state.messages.AISettings
	copyLabel, entryCopyLabel := m.MCPCopy, m.MCPCopyEntry
	if view.previewReady && !view.copyReady {
		copyLabel, entryCopyLabel = m.MCPTemplateCopy, m.MCPTemplateCopyEntry
	}
	copyEnabled := view.previewReady
	column := ui.Column().Pad(18).Gap(14)
	page.matchAnchor(view.title, column, 0)
	column.Children(func() {
		ui.Text(view.title).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text)
		ui.Wrap(view.description).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(18)
		if ui.Select(view.client, aiMCPClients[:], aiMCPClientName).Label(view.title).FillWidth().Height(36).Changed() {
			agent := view.agent
			ui.After(func() { state.aiChooseMCPClient(*view.client, agent) })
		}
		if view.hint != "" {
			ui.Wrap(view.hint).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(18)
		}
		ui.Column().Background(pal.surfaceSoft).Border(1, pal.line).Radius(radius.control).Children(func() {
			path := view.client.serverPath()
			ui.Row().PadSides(10, 14, 10, 14).Items(ui.Center).Children(func() {
				ui.Text(aiMCPPreviewFormat(*view.client, m)).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.muted)
				ui.Flow().Grow(1).MinWidth(0).Gap(8).LineGap(8).Justify(ui.End).Children(func() {
					page.mcpCopyButton(view.copyID, copyLabel, !copyEnabled)
					if path != "" {
						entryID := hitAISetMCPCopyEntry
						if view.agent {
							entryID = hitAISetAgentCopyEntry
						}
						page.mcpCopyButton(entryID, entryCopyLabel, !copyEnabled)
					}
				})
			})
			if path != "" && view.copyReady {
				ui.Wrap(fmt.Sprintf(m.MCPEntryHintFmt, path)).MarginSides(0, 14, 10, 14).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(18)
			}
			ui.Column().MarginSides(0, 14, 14, 14).Children(func() {
				if !view.previewReady {
					ui.Wrap(view.preview).FontSize(aiSizes.mono).LineHeight(aiSizes.monoLine).Color(pal.muted)
					return
				}
				// Wrap by monospace cells, preserving JSON indentation and newlines.
				cell, _ := ui.Canvas().MonoCellSize(aiSizes.mono, 0)
				cols := max(1, int((page.width-36-28-2)/max(cell, 1)))
				*view.lines, _ = aiMonoWrap((*view.lines)[:0], view.preview, cols, len(view.preview)+1)
				for _, line := range *view.lines {
					ui.Text(line).Mono().FontSize(aiSizes.mono).LineHeight(aiSizes.monoLine).Color(pal.text)
				}
			})
		})
		if view.footer != "" {
			ui.Wrap(view.footer).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(18)
		}
	})
}
