package workbench

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/style"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/ai/gate"
	"motty/internal/ai/probe"
	"motty/internal/ai/risk"
	"motty/internal/ai/store"
)

// Heights of the rows the assistant's section adds to the page. The page's own
// rows are settingsRowHeight tall.
const (
	aiProviderRowHeight = float32(58)
	aiFooterRowHeight   = float32(56)
	aiModelRowHeight    = float32(44)
	aiStatusRowHeight   = float32(34)
	aiPagerRowHeight    = float32(40)
	aiAddRowHeight      = float32(58)
)

// The roots name the controls of the assistant's dialogs in the window's Tree.
// A dialog's choices are declared in a Page of its own, so a click and the arrow
// keys reach the choice the way they reach one on the settings page.
const (
	aiProbeBodyRoot     = "ai-probe-body"
	aiReasoningBodyRoot = "ai-reasoning-body"
)

// The values the assistant's choices offer. A Choice writes one of these itself;
// the changed callback stores it.
var (
	aiRiskChoices         = [...]risk.Level{risk.Low, risk.Medium, risk.High}
	aiContextChoices      = [...]int{0, 30, 60, 120}
	aiTextLimitChoices    = [...]int{1, 4, 8} // MiB, as stored in ai.attachment_text_mib
	aiMCPModeChoices      = [...]gate.Mode{gate.ModeObserve, gate.ModeAsk, gate.ModeAllowAll}
	aiAgentModeChoices    = [...]gate.Mode{gate.ModeObserve, gate.ModeAsk, gate.ModeAllowAll}
	aiProbeConcChoices    = [...]int{1, 2, 4, 8}
	aiProbeTimeoutChoices = [...]time.Duration{
		5 * time.Second, 10 * time.Second, 15 * time.Second, 30 * time.Second,
	}
	aiReasoningModeChoices   = [...]int{0, 1, 2} // auto, enabled, disabled
	aiReasoningPresetChoices = [...]int{0, 1, 2} // 3, 6, 2 tiers
	aiFormKindChoices        = [...]string{store.KindOpenAI, store.KindAnthropic}
	aiFormAuthChoices        = [...]string{store.AuthStyleAPIKey, store.AuthStyleBearer}
	aiFormFormatChoices      = [...]string{"", store.APIFormatResponses}
	aiModelFilterChoices     = [...]aiModelFilter{
		aiModelFilterAll,
		aiModelFilterAvailable,
		aiModelFilterFailed,
		aiModelFilterEnabled,
	}
	aiModelSortChoices = [...]aiModelSort{
		aiModelSortDefault,
		aiModelSortLatencyAsc,
		aiModelSortLatencyDesc,
		aiModelSortNameAsc,
	}
)

func (state *State) aiRiskLabel(level risk.Level) string {
	switch level {
	case risk.Medium:
		return state.messages.AISettings.RiskMedium
	case risk.High:
		return state.messages.AISettings.RiskHigh
	}
	return state.messages.AISettings.RiskLow
}

// aiRiskSetting is the value of ai.auto_up_to for level.
func aiRiskSetting(level risk.Level) string {
	switch level {
	case risk.Medium:
		return "medium"
	case risk.High:
		return "high"
	}
	return "low"
}

func (state *State) aiContextLabel(lines int) string {
	if lines == 0 {
		return state.messages.AISettings.ContextOff
	}
	return strconv.Itoa(lines)
}

func aiTextLimitLabel(mib int) string { return strconv.Itoa(mib) + " MiB" }

func (state *State) aiMCPModeLabel(mode gate.Mode) string {
	switch mode {
	case gate.ModeAsk:
		return state.messages.AISettings.MCPModeAsk
	case gate.ModeAllowAll:
		return state.messages.AISettings.MCPModeAllowAll
	}
	return state.messages.AISettings.MCPModeObserve
}

func (state *State) aiAgentModeLabel(mode gate.Mode) string {
	switch mode {
	case gate.ModeAsk:
		return state.messages.AISettings.AgentModeRun
	case gate.ModeAllowAll:
		return state.messages.AISettings.MCPModeAllowAll
	}
	return state.messages.AISettings.AgentModeObserve
}

func aiProbeConcurrencyLabel(value int) string { return strconv.Itoa(value) }

func aiProbeTimeoutLabel(value time.Duration) string {
	return strconv.Itoa(int(value/time.Second)) + "s"
}

func (state *State) aiReasoningModeLabel(mode int) string {
	switch mode {
	case 1:
		return state.messages.AISettings.ModelReasoningEnable
	case 2:
		return state.messages.AISettings.ModelReasoningDisable
	}
	return state.messages.AISettings.ModelReasoningAuto
}

func (state *State) aiReasoningModeDescription(mode int) string {
	switch mode {
	case 1:
		return state.messages.AISettings.ModelReasoningEnableDesc
	case 2:
		return state.messages.AISettings.ModelReasoningDisableDesc
	}
	return state.messages.AISettings.ModelReasoningAutoDesc
}

func (state *State) aiReasoningPresetLabel(preset int) string {
	switch preset {
	case 1:
		return state.messages.AISettings.ModelReasoningPreset6
	case 2:
		return state.messages.AISettings.ModelReasoningPreset2
	}
	return state.messages.AISettings.ModelReasoningPreset3
}

func (state *State) aiReasoningPresetDescription(preset int) string {
	switch preset {
	case 1:
		return state.messages.AISettings.ModelReasoningPresetDesc1
	case 2:
		return state.messages.AISettings.ModelReasoningPresetDesc2
	}
	return state.messages.AISettings.ModelReasoningPresetDesc0
}

func (state *State) aiProviderKindLabel(kind string) string {
	if kind == store.KindAnthropic {
		return state.messages.AISettings.ProviderKindClaude
	}
	return state.messages.AISettings.ProviderKindOpenAI
}

func (state *State) aiAuthStyleLabel(style string) string {
	if style == store.AuthStyleBearer {
		return state.messages.AISettings.FormAuthBearer
	}
	return state.messages.AISettings.FormAuthAPIKey
}

func (state *State) aiFormatLabel(format string) string {
	if format == store.APIFormatResponses {
		return state.messages.AISettings.FormFormatResponses
	}
	return state.messages.AISettings.FormFormatChat
}

// applyAIMCPMode stores the shared HTTP access level the choice already wrote.
// Full access is asked for, not written: the confirmation stores it.
func (state *State) applyAIMCPMode(mode gate.Mode) {
	switch mode {
	case gate.ModeAllowAll:
		if state.ai.settings.mcpMode != gate.ModeAllowAll {
			state.ai.cfg.dialog = aiDialogMCPAllowAll
		}
	case gate.ModeAsk:
		state.aiPut("ai.mcp.mode", "ask")
	default:
		state.aiPut("ai.mcp.mode", "observe")
	}
}

// aiText is a row of one line of text.
func (page *settingsPage) aiText(height float32, value string, size float32, weight float32, color gfx.Color) {
	page.rowOf(height).PadX(18).Children(func() {
		ui.Text(page.c, value).FontSize(size).Weight(weight).Color(color)
	})
}

// aiFrame declares a row's name and explanation, wrapping to the room the control
// leaves, and the control at the right edge. control declares the control; the row
// is declared as the page's own rows are (settingsPage.line), only the height and
// the explanation's color differ.
func (page *settingsPage) aiFrame(height float32, label, description string, descriptionColor gfx.Color, control func()) {
	page.aiFrameFor(gfx.ID{}, height, label, description, descriptionColor, control)
}

// aiFrameFor is aiFrame whose words label the control with that identity (see
// lineFor): pressing them flips the switch that control declares.
func (page *settingsPage) aiFrameFor(labelFor gfx.ID, height float32, label, description string, descriptionColor gfx.Color, control func()) {
	c, pal := page.c, page.state.pal
	row := page.rowOf(height).PadX(18).Gap(24)
	page.matchAnchor(label, row, 0)
	row.Children(func() {
		words := ui.Column(c).Grow(1).Children(func() {
			ui.Text(c, label).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text).LineHeight(21)
			ui.Paragraph(c, description, settingsDescLines).FontSize(metrics.FontSizeS).Color(descriptionColor).LineHeight(15).MarginSides(1, 0, 0, 0)
		})
		page.labels(labelFor, words, label, false)
		control()
	})
}

type aiButtonStyle uint8

const (
	aiButtonOutline aiButtonStyle = iota
	aiButtonPrimary
	aiButtonDanger
)

const (
	aiSwitchWidth  = float32(36)
	aiSwitchHeight = float32(20)

	aiStepsValueWidth   = float32(64)
	aiStepsControlWidth = float32(160)
)

// paintAISettings paints the assistant's category: default reply model,
// side-by-side provider/model workbench (falling back to stacked on narrow
// viewports), core behaviour and bottom advanced limits.
func (state *State) paintAISettings(page *settingsPage) {
	state.paintAISettingsHead(page)
	page.groups(func() {
		state.paintAIDefaultModelCard(page)
		if page.width >= 600 && state.ai.storeErr == nil {
			state.paintAIWorkbenchSplit(page)
		} else {
			state.paintAIProviders(page)
			state.paintAICLIAuth(page)
			state.paintAIModels(page)
		}
		state.paintAIBehaviour(page)
	})
}

type aiDefaultModelChoice struct {
	key        string
	providerID string
	modelName  string
	label      string
	detail     string
	search     string
}

func (state *State) paintAIDefaultModelCard(page *settingsPage) {
	sec, m, pal, c := state.messages.Sections, state.messages.AISettings, state.pal, page.c
	cfg := &state.ai.cfg
	options := cfg.defaultModelOptions[:0]
	keys := cfg.defaultModelKeys[:0]
	currentIdx := -1
	for _, provider := range state.ai.providers {
		isCLI := store.IsCLIKind(provider.Kind)
		for _, model := range state.ai.models {
			if model.ProviderID != provider.ID {
				continue
			}
			isDef := state.aiIsDefault(provider.ID, model.Name)
			if (!provider.Enabled || !model.Enabled) && !isDef {
				continue
			}
			if isDef {
				currentIdx = len(options)
			}
			fullLabel := state.aiModelLabel(isCLI, model)
			primary, groupSuffix, hasGroup := strings.Cut(fullLabel, " · ")
			detail := provider.Name
			if hasGroup && strings.TrimSpace(groupSuffix) != "" {
				detail = provider.Name + " · " + strings.TrimSpace(groupSuffix)
			} else {
				primary = fullLabel
			}
			key := provider.ID + "\x00" + model.Name
			keys = append(keys, key)
			options = append(options, aiDefaultModelChoice{
				key:        key,
				providerID: provider.ID,
				modelName:  model.Name,
				label:      primary,
				detail:     detail,
				search:     provider.Name + " " + model.Name + " " + fullLabel,
			})
		}
	}
	cfg.defaultModelOptions = options
	cfg.defaultModelKeys = keys
	page.group(sec.AIDefaultModelGroup, func() {
		controlWidth := min(max(min(float32(320), max(float32(210), page.width*0.44)), 0), max(page.width-60, 0))
		if len(options) == 0 {
			page.lineWith(sec.AIDefaultModelRow, sec.AIDefaultModelDesc, controlWidth, func() {
				ui.Text(c, sec.AIDefaultModelNone).FontSize(metrics.FontSizeS).Color(pal.muted).TextEnd()
			})
			return
		}
		if currentIdx < 0 {
			currentIdx = 0
		}
		cfg.defaultModelChoice = options[currentIdx].key
		page.lineWith(sec.AIDefaultModelRow, sec.AIDefaultModelDesc, controlWidth, func() {
			combo := ui.Combobox(c, &cfg.defaultModelChoice, cfg.defaultModelKeys, nil, sec.AIDefaultModelRow).
				Describe(func(i int) ui.ComboboxOption {
					opt := cfg.defaultModelOptions[i]
					return ui.ComboboxOption{Label: opt.label, Detail: opt.detail, Search: opt.search}
				}).
				Placeholder(sec.AIDefaultModelSearchPH).
				Empty(m.ModelsSearchEmpty).
				Width(controlWidth).
				Hit(hitAIDefaultModelSelect, sec.AIDefaultModelRow)
			if combo.Changed() {
				if providerID, modelName, ok := strings.Cut(cfg.defaultModelChoice, "\x00"); ok && providerID != "" && modelName != "" {
					c.After(func() { state.aiSetGlobalDefaultModel(providerID, modelName) })
				}
			}
		})
	})
}

func (state *State) paintAIWorkbenchSplit(page *settingsPage) {
	c, pal, m, sec := page.c, state.pal, state.messages.AISettings, state.messages.Sections
	providers := state.ai.providers
	count := min(len(providers), aiMaxProviderRows)
	selected, hasSelected := state.aiSelectedProvider()
	const (
		masterWidth       = float32(248)
		splitHeaderHeight = float32(52)
	)
	detailWidth := max(page.width-masterWidth-1, 280)

	page.group(sec.AIWorkbenchGroup, func() {
		ui.Row(c).FillWidth().Items(ui.Stretch).Children(func() {
			master := ui.Column(c).Width(masterWidth).Shrink(0).Background(withAlpha(pal.workspace, 0.42))
			page.matchAnchor(m.ProvidersTitle, master, 0)
			master.Children(func() {
				ui.Row(c).Height(splitHeaderHeight).PadX(14).Items(ui.Center).Justify(ui.Between).Children(func() {
					ui.Text(c, m.ProvidersTitle).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(pal.muted).LineHeight(18)
					if len(providers) > 0 {
						ui.Row(c).Height(18).PadX(6).Center().Radius(9).Background(pal.surfaceSoft).Children(func() {
							ui.Text(c, strconv.Itoa(len(providers))).FontSize(metrics.FontSizeS).Color(pal.muted)
						})
					}
				})
				ui.Column(c).Height(1).Background(withAlpha(pal.line, 0.7))

				ui.Column(c).FillWidth().Pad(8).Gap(6).Grow(1).Children(func() {
					if len(providers) == 0 {
						ui.Paragraph(c, m.ProvidersEmpty, 3).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(18).MarginSides(8, 6, 8, 6)
					}
					for index := 0; index < count; index++ {
						provider := providers[index]
						isSelected := hasSelected && provider.ID == selected.ID
						_, enabledCnt := state.aiModelsOf(provider.ID)
						sub := sec.AIProviderOff
						if provider.Enabled {
							sub = fmt.Sprintf(sec.AIProviderActiveFmt, enabledCnt)
						}
						cardBg, borderCol := gfx.Color{}, gfx.Color{}
						if isSelected {
							cardBg, borderCol = pal.surface, withAlpha(pal.accent, 0.42)
						}
						nameColor := pal.text
						if !provider.Enabled {
							nameColor = pal.muted
						}
						itemBox := ui.Column(c).FillWidth().PadSides(8, 10, 8, 10).Gap(6).
							Background(cardBg).Radius(radius.control).Border(1, borderCol).
							Hover(ui.Look{}.Background(pal.surfaceSoft))
						itemBox.HitWith(hitAISetProviderRow.At(index), provider.Name, gfx.HitOptions{
							Role: gfx.RoleButton, Selected: isSelected, Cursor: gfx.PointerCursorHand,
						})
						itemBox.Children(func() {
							ui.Row(c).FillWidth().Gap(8).Items(ui.Center).Children(func() {
								if isSelected {
									ui.Column(c).Width(3).Height(20).Radius(1.5).Background(pal.accent).Shrink(0)
								}
								ui.Icon(c, aiProviderIcon(provider)).Size(17, 17).Color(nameColor).Shrink(0)
								ui.Column(c).Grow(1).Shrink(1).Children(func() {
									ui.Text(c, provider.Name).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(nameColor).LineHeight(19).Ellipsis()
									ui.Text(c, sub).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(15).Ellipsis()
								})
								page.switchSlot(hitAISetProviderSwitch.At(index), provider.Enabled, false, m.ProviderEnabled+" "+provider.Name)
							})
							if isSelected {
								ui.Column(c).Height(1).Background(withAlpha(pal.line, 0.45))
								ui.Row(c).FillWidth().Gap(6).PadSides(2, 0, 0, 0).Justify(ui.End).Items(ui.Center).Children(func() {
									page.button(hitAISetProviderEdit.At(index), m.ProviderEdit, aiButtonOutline, false)
									page.button(hitAISetProviderDelete.At(index), m.ProviderDelete, aiButtonOutline, false)
								})
							}
						})
					}
				})

				ui.Column(c).Height(1).Background(withAlpha(pal.line, 0.7))
				ui.Row(c).Height(48).PadX(10).Gap(8).Items(ui.Center).Justify(ui.End).Children(func() {
					page.button(hitAISetProviderImport, m.ProviderImport, aiButtonOutline, false)
					page.button(hitAISetProviderAdd, m.ProviderAdd, aiButtonPrimary, false)
				})
			})

			ui.Column(c).Width(1).Background(withAlpha(pal.line, 0.75))

			detail := ui.Column(c).Grow(1).Shrink(1)
			page.matchAnchor(m.ModelsTitle, detail, 0)
			detail.Children(func() {
				if !hasSelected {
					ui.Row(c).Height(splitHeaderHeight).PadX(18).Items(ui.Center).Children(func() {
						ui.Text(c, m.ModelsTitle).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(pal.muted).LineHeight(18)
					})
					ui.Column(c).Height(1).Background(withAlpha(pal.line, 0.7))
					ui.Row(c).MinHeight(140).PadX(18).Items(ui.Center).Children(func() {
						ui.Text(c, m.ModelsNoProvider).FontSize(metrics.FontSizeS).Color(pal.muted)
					})
					return
				}

				savedWidth, savedRows := page.width, page.rows
				page.width = detailWidth
				page.rows = 0
				defer func() {
					page.width = savedWidth
					page.rows = savedRows + 1
				}()

				ui.Row(c).FillWidth().Height(splitHeaderHeight).PadX(18).Gap(10).Items(ui.Center).Background(withAlpha(pal.workspace, 0.25)).Children(func() {
					ui.Icon(c, aiProviderIcon(selected)).Size(18, 18).Color(pal.text).Shrink(0)
					ui.Column(c).Grow(1).Shrink(1).Gap(1).Children(func() {
						ui.Text(c, selected.Name).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(pal.text).LineHeight(19).Ellipsis()
						ui.Text(c, state.aiProviderMeta(selected)).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(15).Ellipsis()
					})
				})
				ui.Column(c).Height(1).Background(withAlpha(pal.line, 0.7))

				if store.IsCLIKind(selected.Kind) {
					page.aiFrame(settingsRowHeight, m.CLIAuthTitle, state.aiCLIAuthStatus(selected), pal.muted, func() {
						state.declareAICLIAuthButtons(page, selected)
					})
				}
				state.paintAIModelsBody(page, selected, true)
			})
		})
	})
}

// paintMCPSettings paints the external-access category. It shares the
// assistant's stored choices, so it loads them the same way.
func (state *State) paintMCPSettings(page *settingsPage) {
	state.paintAISettingsHead(page)
	page.groups(func() { state.paintAIMCP(page) })
}

// paintAISettingsHead queues the first load of the stored choices and shows why
// the last change could not be stored.
func (state *State) paintAISettingsHead(page *settingsPage) {
	cfg := &state.ai.cfg
	if !state.ai.storeTried && !cfg.loadPosted {
		// A page restored at startup is painted before it was opened; load the
		// choices off the paint path.
		cfg.loadPosted = true
		state.aiPost(func(s *State) { s.aiSettingsOpened() })
	}

	if cfg.notice != "" {
		ui.Text(page.c, cfg.notice).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(state.pal.danger).LineHeight(20).MarginSides(-4, 4, 8, 4)
	}
}

func (state *State) paintAIProviders(page *settingsPage) {
	c, pal, m := page.c, state.pal, state.messages.AISettings
	providers := state.ai.providers
	if state.ai.storeErr != nil {
		page.group(m.ProvidersTitle, func() {
			page.aiText(settingsRowHeight, fmt.Sprintf(m.StoreErrorFmt, state.ai.storeErr.Error()), metrics.FontSizeS, gfx.WeightRegular, pal.danger)
		})
		return
	}
	count := min(len(providers), aiMaxProviderRows)
	selected, hasSelected := state.aiSelectedProvider()
	page.group(m.ProvidersTitle, func() {
		for index := 0; index < count; index++ {
			provider := providers[index]
			isSelected := hasSelected && provider.ID == selected.ID
			background := gfx.Color{}
			if isSelected {
				background = pal.surfaceSoft
			}
			nameColor := pal.text
			if !provider.Enabled {
				nameColor = pal.muted
			}
			page.separator()
			// The row is the pointer target of its own area, but the switch and the
			// edit and delete buttons sit inside it: its hit is declared on the row
			// itself, before its children paint, so a press on one of them is theirs
			// (a later hit wins at a point). A deferred page hit would be painted over
			// them and swallow their presses.
			row := ui.Column(c).Height(aiProviderRowHeight)
			row.HitWith(hitAISetProviderRow.At(index), provider.Name, gfx.HitOptions{Role: gfx.RoleButton, Selected: isSelected})
			row.Children(func() {
				ui.Row(c).Grow(1).MarginSides(4, 6, 4, 6).PadX(12).Gap(18).Items(ui.Center).Background(background).Radius(radius.control).Children(func() {
					ui.Row(c).Grow(1).Shrink(1).Gap(12).Items(ui.Center).Children(func() {
						ui.Icon(c, aiProviderIcon(provider)).Size(20, 20).Color(nameColor).Shrink(0)
						ui.Column(c).Grow(1).Shrink(1).Children(func() {
							ui.Text(c, provider.Name).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(nameColor).LineHeight(21)
							ui.Text(c, state.aiProviderMeta(provider)).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(18)
						})
					})
					ui.Row(c).Gap(12).Items(ui.Center).Shrink(0).Children(func() {
						page.switchSlot(hitAISetProviderSwitch.At(index), provider.Enabled, false, m.ProviderEnabled+" "+provider.Name)
						ui.Row(c).Gap(8).Children(func() {
							page.button(hitAISetProviderEdit.At(index), m.ProviderEdit, aiButtonOutline, false)
							page.button(hitAISetProviderDelete.At(index), m.ProviderDelete, aiButtonOutline, false)
						})
					})
				})
			})
		}
		page.rowOf(aiFooterRowHeight).PadX(18).Gap(12).Children(func() {
			if len(providers) == 0 {
				ui.Text(c, m.ProvidersEmpty).FontSize(metrics.FontSizeS).Color(pal.muted)
			}
			ui.Spacer(c)
			page.button(hitAISetProviderImport, m.ProviderImport, aiButtonOutline, false)
			page.button(hitAISetProviderAdd, m.ProviderAdd, aiButtonPrimary, false)
		})
	})
}

// aiProviderMeta is the line under a provider's name: its kind, address and
// whether a key is saved. The key itself never reaches it.
func (state *State) aiProviderMeta(provider store.Provider) string {
	m := state.messages.AISettings
	if store.IsCLIKind(provider.Kind) {
		path := provider.CLIPath
		if path == "" {
			path = m.CLIPathDefault
		}
		return aiPresets[aiPresetOf(provider)].label + "  ·  " + path
	}
	kind := m.ProviderKindOpenAI
	if provider.Kind == store.KindAnthropic {
		kind = m.ProviderKindClaude
	}
	address := provider.BaseURL
	if address == "" {
		address = m.ProviderOfficial
	}
	key := m.ProviderNoKey
	if provider.HasKey {
		key = m.ProviderKeySaved
	}
	if provider.Kind == store.KindAnthropic {
		auth := m.ProviderAuthAPIKey
		if provider.AuthStyle == store.AuthStyleBearer {
			auth = m.ProviderAuthBearer
		}
		return kind + "  ·  " + address + "  ·  " + auth + "  ·  " + key
	}
	if provider.APIFormat == store.APIFormatResponses {
		return kind + "  ·  " + m.ProviderFormatResponses + "  ·  " + address + "  ·  " + key
	}
	return kind + "  ·  " + address + "  ·  " + key
}

// aiModelsStatus is the line shown at the top of the model list, if any.
func (state *State) aiModelsStatus() (string, bool) {
	cfg := &state.ai.cfg
	m := state.messages.AISettings
	switch {
	case cfg.modelErr != "":
		return cfg.modelErr, true
	case cfg.fetched && cfg.fetchErr != "":
		return fmt.Sprintf(m.ModelsFailedFmt, cfg.fetchErr), true
	case cfg.fetched && cfg.fetchUnsupported:
		return m.CLIModelsUnsupported, false
	case cfg.fetched:
		if provider, ok := state.aiSelectedProvider(); ok && store.IsCLIKind(provider.Kind) && provider.Kind != store.KindCodexCLI {
			if cfg.fetchCount > 0 {
				return fmt.Sprintf(m.CLIModelsFetchedFmt, cfg.fetchCount), false
			}
			return m.CLIModelsNote, false
		}
		return fmt.Sprintf(m.ModelsFetchedFmt, cfg.fetchCount), false
	}
	return "", false
}

// Codex retains the inference probes added upstream; other CLI catalogs are metadata.
func aiModelChoices(kind string) ([]aiModelFilter, []aiModelSort) {
	if store.IsCLIKind(kind) && !aiCanProbeModels(kind) {
		return []aiModelFilter{aiModelFilterAll, aiModelFilterEnabled}, []aiModelSort{aiModelSortDefault, aiModelSortNameAsc}
	}
	return aiModelFilterChoices[:], aiModelSortChoices[:]
}

func (state *State) paintAIModels(page *settingsPage) {
	pal, m := state.pal, state.messages.AISettings
	provider, ok := state.aiSelectedProvider()
	if state.ai.storeErr != nil || !ok {
		page.group(m.ModelsTitle, func() {
			page.aiText(settingsRowHeight, m.ModelsNoProvider, metrics.FontSizeS, gfx.WeightRegular, pal.muted)
		})
		return
	}
	page.group(m.ModelsTitle, func() {
		state.paintAIModelsBody(page, provider, false)
	})
}

func (state *State) paintAIModelsBody(page *settingsPage, provider store.Provider, inSplit bool) {
	c, pal, m := page.c, state.pal, state.messages.AISettings
	cfg := &state.ai.cfg
	total, enabled := state.aiModelsOf(provider.ID)
	status, failed := state.aiModelsStatus()
	fetchLabel := m.ModelsFetch
	if provider.Kind == store.KindCodexCLI {
		fetchLabel = m.CodexModelsRefresh
	} else if store.IsCLIKind(provider.Kind) {
		fetchLabel = m.CLIModelsCheck
	}
	description := fmt.Sprintf(m.ModelsDescFmt, total, enabled)
	if cfg.fetch != nil {
		fetchLabel, description = m.ModelsCancel, m.ModelsFetching
	} else if cfg.probeCancel != nil && cfg.probingProvider == provider.ID && cfg.probingModel == "" {
		description = fmt.Sprintf(m.ModelsProbingFmt, cfg.probeProgress[0], cfg.probeProgress[1])
	}
	probeLabel := m.ModelsProbeAll
	if cfg.probeCancel != nil && cfg.probingProvider == provider.ID && cfg.probingModel == "" {
		probeLabel = m.ModelsProbeCancel
	}
	probeable := aiCanProbeModels(provider.Kind)
	headTitle := fmt.Sprintf(m.ModelsOfFmt, provider.Name)
	if inSplit {
		headTitle = m.ModelsTitle
		if status != "" && !failed && cfg.fetch == nil {
			description += "  ·  " + status
			status = ""
		}
	}
	page.aiFrame(settingsRowHeight, headTitle, description, pal.muted, func() {
		ui.Row(c).Gap(8).Items(ui.Center).Shrink(0).Children(func() {
			if probeable {
				page.button(hitAISetModelProbeAll, probeLabel, aiButtonOutline, total == 0)
			}
			page.button(hitAISetFetchModels, fetchLabel, aiButtonOutline, false)
		})
	})

	if status != "" {
		color := pal.muted
		if failed {
			color = pal.danger
		}
		page.aiText(aiStatusRowHeight, status, metrics.FontSizeS, gfx.WeightRegular, color)
	}
	if total == 0 {
		page.aiText(aiModelRowHeight, m.ModelsEmpty, metrics.FontSizeS, gfx.WeightRegular, pal.muted)
	} else {
		page.rowOf(46).PadX(18).Gap(10).Children(func() {
			state.declareAIModelSearchField(c)
		})
		if query := state.aiModelSearchQuery(); query != cfg.modelSearchLast {
			cfg.modelSearchLast = query
			cfg.page = 0
		}
		state.aiClampModelPage()

		totalCnt, availCnt, failCnt, _ := state.aiModelCounts(provider.ID)
		filterName := func(filter aiModelFilter) string {
			switch filter {
			case aiModelFilterAvailable:
				return fmt.Sprintf("%s (%d)", m.ModelFilterAvailable, availCnt)
			case aiModelFilterFailed:
				return fmt.Sprintf("%s (%d)", m.ModelFilterFailed, failCnt)
			case aiModelFilterEnabled:
				return m.ModelFilterEnabled
			default:
				return fmt.Sprintf("%s (%d)", m.ModelFilterAll, totalCnt)
			}
		}
		sortName := func(s aiModelSort) string {
			switch s {
			case aiModelSortLatencyAsc:
				return m.ModelSortLatencyAsc
			case aiModelSortLatencyDesc:
				return m.ModelSortLatencyDesc
			case aiModelSortNameAsc:
				return m.ModelSortNameAsc
			default:
				return m.ModelSortDefault
			}
		}

		const filterSortGap = 12
		filterChoices, sortChoices := aiModelChoices(provider.Kind)
		availWidth := max(page.width-36, 0)
		filterWidth := min(settingsChoiceWidth(page, filterChoices, filterName), availWidth)
		canvas := page.canvas()
		var widestSort float32
		for _, s := range sortChoices {
			widestSort = max(widestSort, canvas.TextWidthWeight(sortName(s), metrics.FontSizeM, gfx.WeightRegular))
		}
		sortWidth := min(widestSort+style.SelectDefaultWidth(metrics), availWidth)

		declareFilter := func() {
			choice := ui.Choice(page.c, &cfg.modelFilter, filterChoices, filterName).Width(filterWidth)
			if choice.Changed() {
				cfg.page = 0
				state.aiSettingsChanged()
			}
		}
		declareSort := func() {
			sortSel := ui.Select(page.c, &cfg.modelSort, sortChoices, sortName).
				Label(m.ModelSortLabel).Width(sortWidth)
			if sortSel.Changed() {
				cfg.page = 0
				state.aiSettingsChanged()
			}
		}
		if filterWidth+filterSortGap+sortWidth <= availWidth {
			page.rowOf(46).PadX(18).Gap(10).Children(func() {
				ui.Row(c).Grow(1).Gap(filterSortGap).Items(ui.Center).Children(func() {
					declareFilter()
					ui.Spacer(c)
					declareSort()
				})
			})
		} else {
			page.rowOf(46).PadX(18).Gap(10).Children(declareFilter)
			page.rowOf(46).PadX(18).Gap(10).Children(declareSort)
		}
	}
	filteredModels := state.aiFilteredModels(provider.ID)
	filteredTotal := len(filteredModels)
	shown := min(max(filteredTotal-cfg.page*aiModelPageSize, 0), aiModelPageSize)
	if filteredTotal == 0 && total > 0 {
		emptyText := m.ModelsEmpty
		if cfg.modelSearchLast != "" {
			emptyText = m.ModelsSearchEmpty
		}
		page.aiText(aiModelRowHeight, emptyText, metrics.FontSizeS, gfx.WeightRegular, pal.muted)
	}
	defaultColWidth := float32(76)
	probeColWidth := float32(92)
	if inSplit {
		defaultColWidth = 68
		probeColWidth = 80
	}
	for row := 0; row < shown; row++ {
		model := filteredModels[cfg.page*aiModelPageSize+row]
		isDefault := state.aiIsDefault(provider.ID, model.Name)
		nameColor := pal.text
		nameWeight := gfx.WeightRegular
		if isDefault {
			nameWeight = gfx.WeightMedium
		} else if !model.Enabled {
			nameColor = pal.muted
		}
		res, hasRes := state.aiGetProbeResult(provider.ID, model.Name)
		isProbing := state.aiIsProbing(provider.ID, model.Name)

		page.rowOf(aiModelRowHeight).PadX(16).Gap(8).Children(func() {
			label := state.aiModelLabel(store.IsCLIKind(provider.Kind), model)
			ui.Row(c).Grow(1).Shrink(1).Gap(6).Items(ui.Center).Children(func() {
				ui.Text(c, label).FontSize(metrics.FontSizeM).Weight(nameWeight).Color(nameColor).Shrink(1).Ellipsis().MarginSides(0, 2, 0, 0)
				_, _, isReasoning, isOverride, isDisabled := state.aiModelReasoningInfo(&model)
				var (
					chipText      string
					chipBg        gfx.Color
					chipTextColor gfx.Color
					chipWeight    float32 = gfx.WeightRegular
				)
				if isDisabled {
					chipText = m.ModelReasoningTagOff
					chipBg = pal.surfaceSoft
					chipTextColor = pal.muted
				} else if isOverride {
					chipText = m.ModelReasoningTagManual
					chipBg = pal.accentSoft
					chipTextColor = pal.accent
					chipWeight = gfx.WeightMedium
				} else if isReasoning {
					chipText = m.ModelReasoningTagAuto
					chipBg = pal.surfaceSoft
					chipTextColor = pal.accent
					chipWeight = gfx.WeightMedium
				} else {
					chipText = m.ModelReasoningTagAuto
					chipBg = pal.surfaceSoft
					chipTextColor = pal.muted
				}
				reasoningBox := ui.Row(c).Height(20).PadX(7).Center().Radius(10).Background(chipBg).Shrink(0)
				page.hitOn(reasoningBox, hitAISetModelReasoning.At(row), chipText, gfx.HitOptions{Role: gfx.RoleButton})
				reasoningBox.Children(func() {
					ui.Text(c, chipText).FontSize(metrics.FontSizeS).Color(chipTextColor).Weight(chipWeight)
				})
			})

			if !probeable {
				if !inSplit {
					ui.Row(c).Width(probeColWidth).Shrink(0)
				}
			} else if isProbing {
				ui.Row(c).Width(probeColWidth).Height(24).Center().Background(pal.surfaceSoft).Radius(12).Shrink(0).Children(func() {
					ui.Text(c, m.ModelProbing).FontSize(metrics.FontSizeS).Color(pal.muted)
				})
			} else if hasRes {
				switch res.Status {
				case probe.StatusSuccess:
					ms := res.Latency.Milliseconds()
					badgeText := fmt.Sprintf("%dms", ms)
					textColor := pal.success
					if ms >= 800 && ms < 2500 {
						textColor = pal.warning
					} else if ms >= 2500 {
						textColor = pal.danger
					}
					box := ui.Row(c).Width(probeColWidth).Height(24).Center().Background(pal.surfaceSoft).Radius(12).Shrink(0)
					page.hitOn(box, hitAISetModelProbe.At(row), badgeText, gfx.HitOptions{Role: gfx.RoleButton})
					box.Children(func() {
						ui.Text(c, "✓ "+badgeText).FontSize(metrics.FontSizeS).Color(textColor).Weight(gfx.WeightMedium)
					})
				case probe.StatusFailed:
					box := ui.Row(c).Width(probeColWidth).Height(24).Center().Background(pal.surfaceSoft).Radius(12).Shrink(0)
					page.hitOn(box, hitAISetModelProbe.At(row), m.ModelProbeFailed, gfx.HitOptions{Role: gfx.RoleButton})
					box.Children(func() {
						ui.Text(c, "✗ "+m.ModelProbeFailed).FontSize(metrics.FontSizeS).Color(pal.danger).Weight(gfx.WeightMedium)
					})
				case probe.StatusSkipped:
					ui.Row(c).Width(probeColWidth).Height(24).Center().Background(pal.surfaceSoft).Radius(12).Shrink(0).Children(func() {
						ui.Text(c, m.ModelProbeSkipped).FontSize(metrics.FontSizeS).Color(pal.muted)
					})
				default:
					ui.Row(c).Width(probeColWidth).Center().Shrink(0).Children(func() {
						page.button(hitAISetModelProbe.At(row), m.ModelProbe, aiButtonOutline, false)
					})
				}
			} else {
				ui.Row(c).Width(probeColWidth).Center().Shrink(0).Children(func() {
					page.button(hitAISetModelProbe.At(row), m.ModelProbe, aiButtonOutline, false)
				})
			}

			ui.Row(c).Width(defaultColWidth).Center().Shrink(0).Children(func() {
				if isDefault {
					ui.Row(c).Height(20).PadX(8).Center().Background(pal.accentSoft).Radius(10).Children(func() {
						ui.Text(c, m.ModelDefault).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(pal.accent)
					})
				} else {
					page.button(hitAISetModelUse.At(row), m.ModelUse, aiButtonOutline, false)
				}
			})
			page.switchSlot(hitAISetModelSwitch.At(row), model.Enabled, isDefault, m.ModelEnabled+" "+model.Name)
		})
	}
	if filteredTotal > aiModelPageSize {
		first := cfg.page*aiModelPageSize + 1
		page.rowOf(aiPagerRowHeight).PadX(18).Gap(8).Children(func() {
			ui.Text(c, fmt.Sprintf(m.ModelPageFmt, first, first+shown-1, filteredTotal)).FontSize(metrics.FontSizeS).Color(pal.muted)
			ui.Spacer(c)
			page.button(hitAISetModelPrev, m.ModelPrev, aiButtonOutline, cfg.page == 0)
			page.button(hitAISetModelNext, m.ModelNext, aiButtonOutline, first+shown-1 >= filteredTotal)
		})
	}

	page.rowOf(aiAddRowHeight).PadX(18).Gap(10).Children(func() {
		state.declareAIModelField(c)
		page.button(hitAISetModelAdd, m.ModelAdd, aiButtonOutline, false)
	})
}

// bindAIInputFields binds the page's handles to the editors the application
// reads. The editors keep their addresses for the config's life, so this runs
// once.
func (state *State) bindAIInputFields() {
	cfg := &state.ai.cfg
	if cfg.inputBound {
		return
	}
	cfg.inputBound = true
	cfg.modelSearch.Restrict(printableLine, 200)
	cfg.modelInput.Restrict(modelNameRune, 200)
	cfg.stepsInput.Restrict(decimalDigit, 3)
	cfg.mcpPortInput.Restrict(decimalDigit, 5)
	cfg.modelSearchField.Bind(&cfg.modelSearch)
	cfg.modelField.Bind(&cfg.modelInput)
	cfg.mcpPortField.Bind(&cfg.mcpPortInput)
	// Seed the count before binding, so the first paint shows the stored value
	// instead of reporting the seed as an edit. An edit already open (a press
	// before the first paint) keeps what it selected.
	if !cfg.stepsEditing {
		cfg.stepsInput.SetSelection(text.Range{Start: 0, End: cfg.stepsInput.RuneCount()})
		cfg.stepsInput.Insert(strconv.Itoa(state.ai.settings.maxSteps))
	}
	cfg.stepsField.Bind(&cfg.stepsInput)
	// The count was centred in the hand-painted field it replaced.
	cfg.stepsField.Alignment = gfx.AlignCenter
}

// declareAIModelSearchField declares the search field used to filter models in
// the selected provider's list.
func (state *State) declareAIModelSearchField(c ui.C) ui.Box {
	state.bindAIInputFields()
	cfg := &state.ai.cfg
	m := state.messages.AISettings
	field := ui.TextField(c, &cfg.modelSearchField, m.ModelSearchPH, m.ModelSearchPH, ui.WithID(hitAISetModelSearch)).
		Icon(lucideIcons[iconSearch]).Grow(1).MinWidth(40).Height(32)
	if cfg.modelSearch.RuneCount() > 0 {
		field = field.Action(lucideIcons[iconClose], state.messages.SearchClear)
		if field.ActionClicked() {
			cfg.modelSearch = newModelSearch()
			cfg.modelSearchLast = ""
			cfg.page = 0
		}
	}
	return field
}

// declareAIModelField declares the field a model is added by name in.
func (state *State) declareAIModelField(c ui.C) ui.Box {
	state.bindAIInputFields()
	m := state.messages.AISettings
	return ui.TextField(c, &state.ai.cfg.modelField, m.ModelAddPH, m.ModelAddPH, ui.WithID(hitAISetModelInput)).
		Grow(1).MinWidth(40).Height(32)
}

// declareAIStepsField declares the step count between its − and + buttons,
// bound to the editor the application reads. While the field has the keyboard
// it opens an edit seeded with the stored count and selected whole, so typing
// replaces the number.
func (state *State) declareAIStepsField(c ui.C) ui.Box {
	cfg := &state.ai.cfg
	state.bindAIInputFields()
	focused := false
	if canvas := c.Canvas(); canvas != nil {
		focused = canvas.Focused() == hitAISetStepsValue
	}
	if focused {
		if !cfg.stepsEditing {
			state.aiBeginStepsEdit()
		}
	} else if !cfg.stepsEditing {
		stored := strconv.Itoa(state.ai.settings.maxSteps)
		if cfg.stepsInput.String() != stored {
			cfg.stepsInput.SetSelection(text.Range{Start: 0, End: cfg.stepsInput.RuneCount()})
			cfg.stepsInput.Insert(stored)
		}
	}
	return ui.TextField(c, &cfg.stepsField, state.messages.AISettings.MaxSteps, "", ui.WithID(hitAISetStepsValue)).
		Size(aiStepsValueWidth, 32)
}

func (state *State) declareAIMCPPortField(c ui.C) ui.Box {
	cfg := &state.ai.cfg
	state.bindAIInputFields()
	if !cfg.mcpPortEditing {
		stored := ""
		if port := state.ai.settings.mcpPort; port != 0 {
			stored = strconv.Itoa(port)
		}
		if cfg.mcpPortInput.String() != stored {
			cfg.mcpPortInput.SetSelection(text.Range{Start: 0, End: cfg.mcpPortInput.RuneCount()})
			cfg.mcpPortInput.Insert(stored)
		}
	}
	m := state.messages.AISettings
	return ui.TextField(c, &cfg.mcpPortField, m.MCPPortAutomatic, m.MCPPort, ui.WithID(hitAISetMCPPort)).
		Size(96, 32)
}

func (state *State) paintAIBehaviour(page *settingsPage) {
	pal, m, sec := state.pal, state.messages.AISettings, state.messages.Sections
	settings := &state.ai.settings

	description, color := m.ClearHistoryDesc, pal.muted
	switch {
	case state.ai.run != nil:
		description = m.ClearHistoryBusy
	case state.ai.cfg.clearedDone:
		description, color = m.ClearHistoryDone, pal.success
	}
	page.group(m.BehaviourTitle, func() {
		risk := settings.autoUpTo
		settingsChoiceRow(page, m.AutoRun, m.AutoRunDesc, &risk, aiRiskChoices[:], state.aiRiskLabel,
			func() { state.aiPut("ai.auto_up_to", aiRiskSetting(risk)) }, nil)
		sendKey := settings.sendKey
		settingsSelectRow(page, m.SendKey, "", &sendKey, settingsAISendKeyChoices[:], state.settingsAISendKeyLabel, nil,
			func() { state.aiPut("ai.send_key", sendKey.String()) })
		page.aiFrameFor(hitAISetHistory, settingsRowHeight, m.History, m.HistoryDesc, pal.muted, func() { page.switchSlot(hitAISetHistory, settings.keepHistory, false, m.History) })
		page.aiFrame(settingsRowHeight, m.ClearHistory, description, color, func() {
			page.button(hitAISetClearHistory, m.ClearHistory, aiButtonDanger, state.ai.run != nil)
		})
	})
	page.advancedGroup(settingsAdvAssistant, sec.AIAdvancedGroup, func() {
		steps := settings.maxSteps
		page.lineWith(m.MaxSteps, m.MaxStepsDesc, aiStepsControlWidth, func() {
			ui.Row(page.c).Gap(6).Shrink(0).Items(ui.Center).Children(func() {
				page.button(hitAISetStepsMinus, "−", aiButtonOutline, steps <= aiStepsMin)
				state.declareAIStepsField(page.c)
				page.button(hitAISetStepsPlus, "+", aiButtonOutline, steps >= aiStepsMax)
			})
		})
		lines := settings.contextLines
		state.paintAITargetLimit(page)
		settingsChoiceRow(page, m.ContextLines, m.ContextLinesDesc, &lines, aiContextChoices[:], state.aiContextLabel,
			func() { state.aiPut("ai.context_lines", strconv.Itoa(lines)) }, nil)
		text := settings.maxTextBytes >> 20
		settingsChoiceRow(page, m.AttachmentTextLimit, m.AttachmentTextLimitDesc, &text, aiTextLimitChoices[:], aiTextLimitLabel,
			func() { state.aiPut("ai.attachment_text_mib", strconv.Itoa(text)) }, nil)
		page.aiFrameFor(hitAISetRedact, settingsRowHeight, m.Redact, m.RedactDesc, pal.muted, func() { page.switchSlot(hitAISetRedact, settings.redact, false, m.Redact) })
	})
}

func (state *State) paintAIMCP(page *settingsPage) {
	c := page.c
	pal, m := state.pal, state.messages.AISettings
	settings := &state.ai.settings

	endpoint := m.MCPOff
	if settings.mcpEnabled {
		endpoint = m.MCPNotRunning
		if url := state.aiMCPURL(); url != "" {
			endpoint = url
		}
	}
	ready := state.aiMCPReady()
	description, color := m.MCPTokenDesc, pal.muted
	if state.ai.cfg.tokenReset {
		description, color = m.MCPResetDone, pal.success
	}
	page.group(m.MCPHTTPTitle, func() {
		ui.Column(c).Pad(18).Children(func() {
			ui.Wrap(c, m.MCPHTTPDescription).FontSize(metrics.FontSizeS).LineHeight(18).Color(pal.muted)
		})
		page.aiFrameFor(hitAISetMCPEnabled, settingsRowHeight, m.MCPEnable, m.MCPEnableDesc, pal.muted, func() {
			ui.Row(c).Gap(8).Items(ui.Center).Shrink(0).Children(func() {
				if !settings.mcpEnabled {
					ui.Text(c, m.MCPOff).FontSize(metrics.FontSizeS).Color(pal.muted)
				}
				page.switchSlot(hitAISetMCPEnabled, settings.mcpEnabled, false, m.MCPEnable)
			})
		})
		if !settings.mcpEnabled {
			if settings.mcpMode == gate.ModeAllowAll {
				page.mcpAccessWarning(m.MCPAllowAllWarning)
			}
			return
		}
		page.mcpFrame(m.MCPPort, m.MCPPortDesc, pal.muted, func() {
			state.declareAIMCPPortField(c)
		})
		mode := settings.mcpMode
		settingsChoiceRow(page, m.MCPMode, m.MCPModeDesc, &mode, aiMCPModeChoices[:], state.aiMCPModeLabel,
			func() { state.applyAIMCPMode(mode) }, nil)
		if settings.mcpMode == gate.ModeAllowAll {
			page.mcpAccessWarning(m.MCPAllowAllWarning)
		}
		endpointColor := pal.muted
		if settings.mcpEnabled && state.ai.mcpError != "" {
			endpoint = fmt.Sprintf(m.MCPListenFailedFmt, state.ai.mcpError)
			endpointColor = pal.danger
		}
		page.mcpFrame(m.MCPEndpoint, endpoint, endpointColor, func() {
			page.mcpCopyButton(hitAISetMCPCopyURL, m.MCPCopyURL, !ready)
		})
		page.mcpFrame(m.MCPToken, description, color, func() {
			// The two token actions do not fit side by side in a narrow page.
			if page.width < 500 {
				ui.Column(c).Gap(8).Children(func() {
					page.mcpCopyButton(hitAISetMCPCopyToken, m.MCPCopyToken, !ready)
					page.button(hitAISetMCPReset, m.MCPReset, aiButtonOutline, false)
				})
				return
			}
			ui.Row(c).Gap(8).Children(func() {
				page.mcpCopyButton(hitAISetMCPCopyToken, m.MCPCopyToken, !ready)
				page.button(hitAISetMCPReset, m.MCPReset, aiButtonOutline, false)
			})
		})
		state.paintAIMCPConfig(page, endpoint, ready)
	})
	state.paintAIAgents(page)
}

func (page *settingsPage) mcpAccessWarning(message string) {
	ui.Column(page.c).PadSides(0, 18, 12, 18).Children(func() {
		ui.Wrap(page.c, message).FontSize(metrics.FontSizeS).LineHeight(18).Color(page.state.pal.danger)
	})
}

// declareAIDialogs declares the assistant's open dialog in the window page.
// The section's controls keep their identities and visuals; the dialog shell,
// its fields, its choices and its buttons are the page's.
func (state *State) declareAIDialogs(c ui.C) {
	if !state.aiSettingsVisible() {
		return
	}
	cfg := &state.ai.cfg
	switch cfg.dialog {
	case aiDialogCLILogin:
		state.declareAICLILogin(c)
	case aiDialogProvider:
		state.declareAIProviderFormDialog(c)
	case aiDialogDelete, aiDialogClear, aiDialogMCPAllowAll, aiDialogAgentAllowAll:
		title, body, action := state.aiConfirmTexts()
		state.declareAIConfirm(c, title, body, action)
	case aiDialogImport:
		state.declareAIImport(c)
	case aiDialogProbe:
		state.declareAIProbe(c)
	case aiDialogModelReasoning:
		state.declareAIReasoning(c)
	}
}

// aiConfirmTexts is the title, body and confirming action of the open
// destructive confirmation.
func (state *State) aiConfirmTexts() (title, body, action string) {
	m, cfg := state.messages.AISettings, &state.ai.cfg
	switch cfg.dialog {
	case aiDialogDelete:
		provider, _ := state.aiProviderByID(cfg.deleteID)
		return m.DeleteTitle, fmt.Sprintf(m.DeleteBodyFmt, provider.Name), m.DeleteConfirm
	case aiDialogClear:
		return m.ClearTitle, m.ClearBody, m.ClearConfirm
	case aiDialogMCPAllowAll:
		body := m.MCPAllowAllBody
		if cfg.notice != "" {
			body += "\n\n" + cfg.notice
		}
		return m.MCPAllowAllTitle, body, m.MCPAllowAllConfirm
	case aiDialogAgentAllowAll:
		body := m.AgentAllowAllBody
		if cfg.notice != "" {
			body += "\n\n" + cfg.notice
		}
		return m.MCPAllowAllTitle, body, m.MCPAllowAllConfirm
	}
	return "", "", ""
}

// declareAIConfirm declares a destructive confirmation in the window page. The
// alert recipe has no ui.Dialog counterpart, so the confirm keeps its wording,
// its cancel emphasis and its destructive action on the dialog's footer. The
// dialog is as tall as its description and footer need.
func (state *State) declareAIConfirm(c ui.C, title, body, action string) {
	const width float32 = 480
	dialog := ui.Dialog(c, ui.DialogSpec{
		Title: title, Description: body, Width: width,
		Layer: dialogLayer, Scope: dialogScope, NoClose: true,
		CloseID: hitAISetConfirmCancel,
	})
	dialog.Footer(func() {
		if ui.Button(c, state.messages.Cancel).Secondary().Shrink(0).AutoFocus().Clicked() {
			c.After(func() { state.aiDialogClick(hitAISetConfirmCancel) })
		}
		if ui.Button(c, action).Destructive().Shrink(0).Clicked() {
			c.After(func() { state.aiDialogClick(hitAISetConfirmAction) })
		}
	})
	if dialog.Dismissed() {
		state.aiDialogClick(hitAISetConfirmCancel)
	}
}

// aiProbeBodyHeight is the probe dialog's body: its two labelled choices.
const aiProbeBodyHeight = 140

// declareAIProbe declares the model-probe dialog in the window page; its two
// choices are page controls.
func (state *State) declareAIProbe(c ui.C) {
	m := state.messages.AISettings
	const width float32 = 460
	dialog := ui.Dialog(c, ui.DialogSpec{
		Title: m.ProbeDialogTitle, Description: m.ProbeDialogDesc, Width: width,
		Layer: dialogLayer, Scope: dialogScope,
		CloseID: hitAISetFormClose,
	})
	dialog.Body(func() { state.declareAIProbeBody(c) })
	dialog.Footer(func() {
		if ui.Button(c, state.messages.Cancel).Secondary().Shrink(0).Clicked() {
			c.After(func() { state.aiDialogClick(hitAISetFormCancel) })
		}
		if ui.Button(c, m.ProbeStartAction).Shrink(0).AutoFocus().Clicked() {
			c.After(func() { state.aiDialogClick(hitAISetProbeStart) })
		}
	})
	if dialog.Dismissed() {
		state.aiCloseDialog()
	}
}

// declareAIReasoning declares the model-reasoning dialog in the window page;
// its mode and preset choices are page controls.
func (state *State) declareAIReasoning(c ui.C) {
	m, cfg := state.messages.AISettings, &state.ai.cfg
	modeHeight := float32(84)
	presetHeight := float32(0)
	if cfg.reasoningMode == 1 {
		presetHeight = 84
	}
	bodyHeight := modeHeight + 4
	if presetHeight > 0 {
		bodyHeight += presetHeight + 10
	}
	const width float32 = 520
	description := fmt.Sprintf("%s (%s)", m.ModelReasoningDesc, cfg.reasoningModelName)
	dialog := ui.Dialog(c, ui.DialogSpec{
		Title: m.ModelReasoningTitle, Description: description, Width: width,
		Layer: dialogLayer, Scope: dialogScope,
		CloseID: hitAISetFormClose,
	})
	dialog.Body(func() { state.declareAIReasoningBody(c, bodyHeight) })
	dialog.Footer(func() {
		if ui.Button(c, state.messages.Cancel).Secondary().Shrink(0).Clicked() {
			c.After(func() { state.aiDialogClick(hitAISetReasoningCancel) })
		}
		if ui.Button(c, m.ModelReasoningSave).Shrink(0).AutoFocus().Clicked() {
			c.After(func() { state.aiDialogClick(hitAISetReasoningSave) })
		}
	})
	if dialog.Dismissed() {
		state.aiCloseDialog()
	}
}

// declareAIProbeBody declares the probe dialog's two choices. The concurrency
// and the timeout are the effective values, so their defaults show as chosen.
func (state *State) declareAIProbeBody(c ui.C) {
	pal, m, cfg := state.pal, state.messages.AISettings, &state.ai.cfg
	ui.Column(c).Height(aiProbeBodyHeight).PadSides(2, 4, 0, 4).Gap(10).Children(func() {
		ui.Text(c, m.ProbeConcurrency).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text)
		concurrency := state.aiProbeConcurrency()
		ui.Row(c).FillWidth().Children(func() {
			if ui.Choice(c, &concurrency, aiProbeConcChoices[:], aiProbeConcurrencyLabel).Fill().Changed() {
				cfg.probeConcurrency = concurrency
			}
		})
		ui.Text(c, m.ProbeTimeout).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text).MarginSides(0, 0, 6, 0)
		timeout := state.aiProbeTimeout()
		ui.Row(c).FillWidth().Children(func() {
			if ui.Choice(c, &timeout, aiProbeTimeoutChoices[:], aiProbeTimeoutLabel).Fill().Changed() {
				cfg.probeTimeout = timeout
			}
		})
	})
}

// declareAIReasoningBody declares the reasoning dialog: the mode, and the effort
// preset only while the mode gives the model a manual choice.
func (state *State) declareAIReasoningBody(c ui.C, height float32) {
	pal, m, cfg := state.pal, state.messages.AISettings, &state.ai.cfg
	ui.Column(c).Height(height).PadSides(2, 4, 0, 4).Gap(10).Children(func() {
		ui.Text(c, m.ModelReasoningMode).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text)
		mode := cfg.reasoningMode
		ui.Row(c).FillWidth().Children(func() {
			if ui.Choice(c, &mode, aiReasoningModeChoices[:], state.aiReasoningModeLabel).Fill().Changed() {
				cfg.reasoningMode = mode
			}
		})
		ui.Text(c, state.aiReasoningModeDescription(cfg.reasoningMode)).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(18)
		if cfg.reasoningMode != 1 {
			return
		}
		ui.Text(c, m.ModelReasoningPreset).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text).MarginSides(0, 0, 10, 0)
		preset := cfg.reasoningPreset
		ui.Row(c).FillWidth().Children(func() {
			if ui.Choice(c, &preset, aiReasoningPresetChoices[:], state.aiReasoningPresetLabel).Fill().Changed() {
				cfg.reasoningPreset = preset
			}
		})
		ui.Text(c, state.aiReasoningPresetDescription(cfg.reasoningPreset)).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(18)
	})
}

// aiPresetIcon is the mark of a preset in the form's select.
func aiPresetIcon(index int) gfx.Icon { return aiPresets[index].icon }
