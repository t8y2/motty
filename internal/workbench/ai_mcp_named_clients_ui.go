package workbench

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var httpClientScopeChoices = []int{0, 1}

func (state *State) httpClientScopeLabel(scope int) string {
	if scope == 0 {
		return state.messages.AISettings.MCPNamedClientAllHosts
	}
	return state.messages.AISettings.MCPNamedClientSelectedHosts
}

func (state *State) httpClientAccessLabel(access string) string {
	m := state.messages.AISettings
	switch access {
	case AgentModeCommands:
		return m.MCPNamedClientAccessAsk
	case AgentModeAllowAll:
		return m.MCPNamedClientAccessAll
	default:
		return m.MCPNamedClientAccessObserve
	}
}

func (state *State) paintHTTPClients(page *settingsPage) {
	cfg, m := &state.ai.cfg, state.messages.AISettings
	description := m.MCPNamedClientsDesc
	if cfg.httpClientError != "" {
		description = cfg.httpClientError
	}
	ui.Column().FillWidth().PadSides(18, 12, 12, 18).Gap(10).Children(func() {
		ui.Wrap(description).FontSize(metrics.FontSizeS).Color(state.pal.muted).LineHeight(18)
		ui.Row().FillWidth().Children(func() {
			ui.Spacer()
			page.button(hitAISetHTTPClientAdd, m.MCPNamedClientAdd, aiButtonPrimary, !state.aiMCPReady())
		})
		if len(cfg.httpClients) == 0 {
			ui.Text(m.MCPNamedClientsNone).FontSize(metrics.FontSizeS).Color(state.pal.muted)
			return
		}
		for index, client := range cfg.httpClients {
			page.separator()
			scope := m.MCPNamedClientAllHosts
			if !client.AllHosts {
				scope = state.httpClientHostSummary(client.HostIDs)
				if scope == "" {
					scope = m.MCPNamedClientSelectedHosts
				}
			}
			permissions := []string{state.httpClientAccessLabel(client.Access)}
			if client.AllowShell {
				permissions = append(permissions, m.MCPNamedClientShell)
			}
			if client.AllowSudo {
				permissions = append(permissions, m.MCPNamedClientSudo)
			}
			if client.SudoNoPassword {
				permissions = append(permissions, m.MCPNamedClientNoPassword)
			}
			if len(client.AllowedTools) > 0 {
				permissions = append(permissions, strings.Join(client.AllowedTools, ", "))
			}
			ui.Row().FillWidth().Gap(12).Items(ui.Center).Children(func() {
				ui.Column().Grow(1).Gap(3).Children(func() {
					ui.Text(client.Name).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(state.pal.text)
					ui.Wrap(scope).FontSize(metrics.FontSizeS).LineHeight(16).Color(state.pal.muted)
					ui.Wrap(strings.Join(permissions, " · ")).FontSize(metrics.FontSizeS).LineHeight(16).Color(state.pal.muted)
				})
				ui.Flow().Gap(6).LineGap(6).Justify(ui.End).Items(ui.Center).Shrink(0).Children(func() {
					page.button(hitAISetHTTPClientEdit.At(index), m.MCPNamedClientReplace, aiButtonOutline, !state.aiMCPReady())
					page.button(hitAISetHTTPClientRevoke.At(index), m.MCPNamedClientRevoke, aiButtonDanger, false)
				})
			})
		}
	})
}

func (state *State) declareHTTPClientDialog() {
	cfg, m := &state.ai.cfg, state.messages.AISettings
	cfg.httpClientName.Restrict(func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-'
	}, 64)
	if !cfg.httpClientNameBound {
		cfg.httpClientNameField.Bind(&cfg.httpClientName)
		cfg.httpClientNameBound = true
	}
	cfg.httpClientTools.Restrict(printableLine, 2000)
	if !cfg.httpClientToolsBound {
		cfg.httpClientToolsField.Bind(&cfg.httpClientTools)
		cfg.httpClientToolsBound = true
	}
	title := m.MCPNamedClientAdd
	if cfg.httpClientEditName != "" {
		title = m.MCPNamedClientReplace
	}
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Width: 580, Height: min(680, dialogViewport().Height-80),
		Layer: dialogLayer, Scope: dialogScope, NoClose: true,
		CloseID: hitAISetHTTPClientFormCancel, InitialFocusID: hitAISetHTTPClientFormName,
	})
	dialog.Body(func() {
		ui.Scroll().FillWidth().Grow(1).Basis(0).MinHeight(0).Scrollbars().Children(func() {
			ui.Column().Gap(10).Children(func() {
				if cfg.httpClientEditName == "" {
					ui.Text(m.MCPNamedClientName).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(state.pal.text)
					ui.TextField(&cfg.httpClientNameField, m.MCPNamedClientName, m.MCPNamedClientNamePH, ui.WithID(hitAISetHTTPClientFormName)).FillWidth().Height(34)
				} else {
					ui.Text(fmt.Sprintf("%s: %s", m.MCPNamedClientName, cfg.httpClientEditName)).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(state.pal.text)
					ui.Wrap(m.MCPNamedClientReplaceWarning).FontSize(metrics.FontSizeS).Color(state.pal.danger).LineHeight(18)
				}
				scope := ui.Choice(&cfg.httpClientScope, httpClientScopeChoices, state.httpClientScopeLabel).Label(m.MCPNamedClientScope).FillWidth().Height(34)
				if scope.Changed() && cfg.httpClientScope == 1 && cfg.httpClientEditName == "" {
					for _, host := range state.httpClientHostChoices() {
						cfg.httpClientHostIDs = append(cfg.httpClientHostIDs, host.CatalogID)
					}
					cfg.httpClientError = ""
				}
				if scope.Changed() && cfg.httpClientScope == 0 {
					cfg.httpClientError = ""
				}
				if cfg.httpClientScope == 1 {
					ui.Wrap(fmt.Sprintf(m.AgentHostsCountFmt, len(state.httpClientHostChoices()))).FontSize(metrics.FontSizeS).Color(state.pal.muted)
					if len(state.httpClientHostChoices()) == 0 {
						ui.Wrap(m.AgentHostsNoneDesc).FontSize(metrics.FontSizeS).Color(state.pal.danger)
					}
					for _, host := range state.httpClientHostChoices() {
						selected := containsString(cfg.httpClientHostIDs, host.CatalogID)
						ui.Checkbox(state.pageFlag(selected), host.Label).Hit(hitAISetHTTPClientHost.At(int(host.ID)), host.Label).FillWidth()
					}
					ui.Wrap(m.MCPNamedClientToolsDesc).FontSize(metrics.FontSizeS).LineHeight(16).Color(state.pal.muted)
				}
				access := cfg.httpClientAccess
				accessChoices := []string{AgentModeReadOnly, AgentModeCommands, AgentModeAllowAll}
				choice := ui.Choice(&access, accessChoices, state.httpClientAccessLabel).Label(m.MCPNamedClientAccess).FillWidth().Height(34)
				if choice.Changed() {
					ui.After(func() { cfg.httpClientAccess = access })
				}
				if cfg.httpClientAccess == AgentModeAllowAll {
					ui.Wrap(m.MCPAllowAllWarning).FontSize(metrics.FontSizeS).Color(state.pal.danger).LineHeight(18)
				}
				ui.Checkbox(state.pageFlag(cfg.httpClientAllowShell), m.MCPNamedClientShell).Hit(hitAISetHTTPClientFormShell, m.MCPNamedClientShell).FillWidth()
				ui.Checkbox(state.pageFlag(cfg.httpClientAllowSudo), m.MCPNamedClientSudo).Hit(hitAISetHTTPClientFormSudo, m.MCPNamedClientSudo).FillWidth()
				ui.Checkbox(state.pageFlag(cfg.httpClientSudoNoPassword), m.MCPNamedClientNoPassword).Hit(hitAISetHTTPClientFormNoPassword, m.MCPNamedClientNoPassword).FillWidth()
				ui.Text(m.MCPNamedClientTools).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(state.pal.text)
				ui.TextField(&cfg.httpClientToolsField, m.MCPNamedClientTools, m.MCPNamedClientToolsPH, ui.WithID(hitAISetHTTPClientFormTools)).FillWidth().Height(34)
				ui.Wrap(m.MCPNamedClientToolsDesc).FontSize(metrics.FontSizeS).LineHeight(16).Color(state.pal.muted)
				if cfg.httpClientError != "" {
					ui.Wrap(cfg.httpClientError).FontSize(metrics.FontSizeS).Color(state.pal.danger).LineHeight(18)
				}
			})
		})
	})
	dialog.Footer(func() {
		if ui.Button(m.MCPNamedClientCancel).Secondary().Shrink(0).Clicked() {
			ui.After(func() { state.aiDialogClick(hitAISetHTTPClientFormCancel) })
		}
		label := m.MCPNamedClientCreate
		if cfg.httpClientEditName != "" {
			label = m.MCPNamedClientSave
		}
		if ui.Button(label).Primary().Shrink(0).Clicked() {
			ui.After(func() { state.aiDialogClick(hitAISetHTTPClientFormSubmit) })
		}
	})
	if dialog.Dismissed() {
		state.aiDialogClick(hitAISetHTTPClientFormCancel)
	}
}

func (state *State) httpClientRevokeTexts() (string, string, string) {
	m := state.messages.AISettings
	return m.MCPNamedClientRevokeTitle,
		fmt.Sprintf(m.MCPNamedClientRevokeBody, state.ai.cfg.httpClientRevokeName),
		m.MCPNamedClientRevokeConfirm
}

func (state *State) declareHTTPClientTokenDialog() {
	cfg, m := &state.ai.cfg, state.messages.AISettings
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.MCPNamedClientTokenTitle, Description: m.MCPNamedClientTokenDesc,
		Width: 560, Layer: dialogLayer, Scope: dialogScope, NoClose: true,
		CloseID: hitAISetHTTPClientTokenClose,
	})
	dialog.Body(func() {
		ui.Column().Gap(12).Children(func() {
			ui.Text(cfg.httpClientTokenName).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(state.pal.text)
			ui.Wrap(cfg.httpClientToken).Mono().FontSize(aiSizes.mono).LineHeight(aiSizes.monoLine).Color(state.pal.text)
			ui.Wrap(m.MCPNamedClientTokenWarning).FontSize(metrics.FontSizeS).Color(state.pal.danger).LineHeight(18)
			if cfg.httpClientProbeStatus != "" {
				ui.Wrap(cfg.httpClientProbeStatus).FontSize(metrics.FontSizeS).Color(state.pal.muted).LineHeight(18)
			}
		})
	})
	dialog.Footer(func() {
		state.aiCopyButtonForToken(hitAISetHTTPClientTokenCopy, m.MCPNamedClientTokenCopy, cfg.httpClientToken != "")
		state.aiCopyButtonForToken(hitAISetHTTPClientTokenConfig, m.MCPNamedClientConfigCopy, cfg.httpClientToken != "" && state.aiMCPReady())
		if ui.Button(m.MCPNamedClientTestConnection).Outline().Shrink(0).Disabled(cfg.httpClientProbeRunning || cfg.httpClientToken == "").Clicked() {
			ui.After(func() { state.aiDialogClick(hitAISetHTTPClientTokenTest) })
		}
		if ui.Button(m.MCPNamedClientTokenClose).Primary().Shrink(0).Clicked() {
			ui.After(func() { state.aiDialogClick(hitAISetHTTPClientTokenClose) })
		}
	})
	if dialog.Dismissed() {
		state.aiDialogClick(hitAISetHTTPClientTokenClose)
	}
}

func (state *State) aiCopyButtonForToken(id gfx.ID, label string, enabled bool) {
	if state.ai.cfg.copyTarget == id {
		switch state.ai.cfg.copied {
		case aiCopyDone:
			label = state.messages.AISettings.MCPCopied
		case aiCopyFailed:
			label = state.messages.AISettings.MCPCopyFailed
		}
	}
	if ui.Button(label).Outline().Shrink(0).Disabled(!enabled).Clicked() {
		ui.After(func() { state.aiDialogClick(id) })
	}
}
