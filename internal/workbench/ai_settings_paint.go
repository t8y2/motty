package workbench

import (
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/style"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/ai/agent"
	"motty/internal/ai/gate"
	"motty/internal/ai/probe"
	"motty/internal/ai/reasoning"
	"motty/internal/ai/risk"
	"motty/internal/ai/store"
)

// Heights of the rows the assistant's section adds to the page. The page's own
// rows are settingsRowHeight tall.
const (
	aiProviderRowHeight    = float32(58)
	aiFooterRowHeight      = float32(56)
	aiModelRowHeight       = float32(44)
	aiStatusRowHeight      = float32(34)
	aiModelExpandRowHeight = float32(40)
	aiAddRowHeight         = float32(58)
)

var hitAISetModelSort = tree.ID(aiSettingsHits, "ai-set-model-sort")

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
		aiModelFilterEnabled,
		aiModelFilterInUse,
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
		// Its own words: the HTTP access level beside it offers "Allow all" too.
		return state.messages.AISettings.AgentModeAllowAll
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
		state.aiPut(mcpModeKey(), "ask")
	default:
		state.aiPut(mcpModeKey(), "observe")
	}
}

// aiText is a row of one line of text.
func (page *settingsPage) aiText(height float32, value string, size float32, weight float32, color gfx.Color) {
	page.rowOf(height).PadX(18).Children(func() {
		ui.Text(value).FontSize(size).Weight(weight).Color(color)
	})
}

// aiFrame declares a row's name and explanation, wrapping to the room the control
// leaves, and the control at the right edge. control declares the control; the row
// is declared as the page's own rows are (settingsPage.line), only the height and
// the explanation's color differ. The words are plain text and never flip a switch.
func (page *settingsPage) aiFrame(height float32, label, description string, descriptionColor gfx.Color, control func()) {
	page.aiFrameAt(label, height, label, description, descriptionColor, control)
}

// aiFrameAt is aiFrame whose row a search opens by anchor rather than by
// its words, for a row named by something the user typed.
func (page *settingsPage) aiFrameAt(anchor string, height float32, label, description string, descriptionColor gfx.Color, control func()) {
	pal := page.state.pal
	row := page.growRow().MinHeight(height).PadX(18).Gap(24)
	page.matchAnchor(anchor, row, 0)
	row.Children(func() {
		ui.Column().Grow(1).Children(func() {
			ui.Paragraph(label, 0).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text)
			ui.Paragraph(description, 0).FontSize(metrics.FontSizeS).Color(descriptionColor).MarginSides(1, 0, 0, 0)
		})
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

var hitAIDefaultModelSelect = tree.ID(settingsHits, "ai-default-model-select")

type aiDefaultModelChoice struct {
	label  string
	detail string
	search string
}

// aiProviderDetail tells providers with the same display name apart by what
// the user configured to reach them.
func aiProviderDetail(provider store.Provider) string {
	if store.IsCLIKind(provider.Kind) {
		if provider.CLIPath != "" {
			if base := filepath.Base(provider.CLIPath); base != "." && base != string(filepath.Separator) {
				return base
			}
		}
		return provider.Kind
	}
	if parsed, err := url.Parse(provider.BaseURL); err == nil && parsed.Host != "" {
		return parsed.Host
	}
	if provider.BaseURL != "" {
		return provider.BaseURL
	}
	return provider.ID
}

func (state *State) paintAIDefaultModelCard(page *settingsPage) {
	m, pal := state.messages.AISettings, state.pal
	cfg := &state.ai.cfg
	options := cfg.defaultModelOptions[:0]
	keys := cfg.defaultModelKeys[:0]
	activeProvider, activeModel := state.aiDefaultModel()
	nameCounts := make(map[string]int, len(state.ai.providers))
	for _, provider := range state.ai.providers {
		if provider.Enabled {
			nameCounts[provider.Name]++
		}
	}
	for _, provider := range state.ai.providers {
		if !provider.Enabled {
			continue
		}
		isCLI := store.IsCLIKind(provider.Kind)
		selected := state.aiProviderModel(provider)
		providerDetail := provider.Name
		if nameCounts[provider.Name] > 1 {
			if extra := aiProviderDetail(provider); extra != "" && extra != providerDetail {
				providerDetail += " · " + extra
			}
		}
		addModel := func(model store.Model) {
			fullLabel := state.aiModelLabel(isCLI, model)
			primary, groupSuffix, hasGroup := strings.Cut(fullLabel, " · ")
			detail := providerDetail
			if hasGroup && strings.TrimSpace(groupSuffix) != "" {
				detail = providerDetail + " · " + strings.TrimSpace(groupSuffix)
			} else {
				primary = fullLabel
			}
			key := provider.ID + "\x00" + model.Name
			keys = append(keys, key)
			options = append(options, aiDefaultModelChoice{
				label:  primary,
				detail: detail,
				search: providerDetail + " " + provider.Name + " " + model.Name + " " + fullLabel,
			})
		}
		listed := false
		for _, model := range state.ai.models {
			if model.ProviderID != provider.ID || (!model.Enabled && model.Name != selected) || !state.aiOffersModel(provider.ID, model.Name) {
				continue
			}
			listed = listed || model.Name == selected
			addModel(model)
		}
		if selected != "" && !listed {
			addModel(store.Model{Name: selected})
		}
	}
	cfg.defaultModelOptions = options
	cfg.defaultModelKeys = keys
	page.group(m.AIDefaultModelGroup, func() {
		controlWidth := min(float32(320), max(float32(210), page.width*0.44), max(page.width-60, 0))
		if len(options) == 0 {
			page.lineWith(m.AIDefaultModelRow, m.AIDefaultModelDesc, controlWidth, func() {
				ui.Text(m.AIDefaultModelNone).FontSize(metrics.FontSizeS).Color(pal.muted).TextEnd()
			})
			return
		}
		cfg.defaultModelChoice = activeProvider + "\x00" + activeModel
		page.lineWith(m.AIDefaultModelRow, m.AIDefaultModelDesc, controlWidth, func() {
			combo := ui.Combobox(&cfg.defaultModelChoice, cfg.defaultModelKeys, nil, m.AIDefaultModelRow).
				Describe(func(i int) ui.ComboboxOption {
					opt := cfg.defaultModelOptions[i]
					return ui.ComboboxOption{Label: opt.label, Detail: opt.detail, Search: opt.search}
				}).
				Placeholder(m.AIDefaultModelSearchPH).
				Empty(m.ModelsSearchEmpty).
				Width(controlWidth).
				Hit(hitAIDefaultModelSelect, m.AIDefaultModelRow)
			if combo.Changed() {
				if providerID, modelName, ok := strings.Cut(cfg.defaultModelChoice, "\x00"); ok && providerID != "" && modelName != "" {
					state.aiSetGlobalDefaultModel(providerID, modelName)
				}
			}
		})
	})
}

// paintAISettings paints the assistant's category: providers, models and how
// it behaves.
func (state *State) paintAISettings(page *settingsPage) {
	state.paintAISettingsHead(page)
	page.groups(func() {
		switch state.settingsSubTab() {
		case settingsTabAIRoutes:
			state.paintRoutes(page)
		case settingsTabAIBehavior:
			state.paintAIBehaviour(page)
			state.paintAIInstructions(page)
			state.paintAIHistory(page)
		case settingsTabAISafety:
			state.paintAISafety(page)
		default:
			state.paintAIDefaultModelCard(page)
			state.paintAIProviders(page)
			state.paintAICLIAuth(page)
			state.paintAIModels(page)
		}
	})
}

// paintAIInstructions is the group of the user's own instructions to the
// assistant.
func (state *State) paintAIInstructions(page *settingsPage) {
	m, cfg := state.messages.AISettings, &state.ai.cfg
	page.group(m.Instructions, func() {
		ui.Column().Pad(18).Gap(10).Children(func() {
			ui.Wrap(m.InstructionsDesc).FontSize(metrics.FontSizeS).Color(state.pal.muted)
			ui.TextArea(&cfg.instructions, m.Instructions, m.InstructionsPH, ui.WithID(hitAIInstructions)).FillWidth().Height(144)
			ui.Row().Children(func() {
				count := utf8.RuneCountInString(cfg.instructions)
				overLimit := count > agent.MaxInstructionRunes
				color := state.pal.muted
				if overLimit {
					color = state.pal.danger
				}
				ui.Text(fmt.Sprintf("%d / %d", count, agent.MaxInstructionRunes)).FontSize(metrics.FontSizeS).Color(color)
				ui.Spacer()
				page.button(hitAISaveInstructions, m.FormSave, aiButtonPrimary, overLimit || cfg.instructions == state.ai.settings.instructions)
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

// aiLoadSettingsOnce queues the first load of the assistant's stored choices,
// for a page or a search that needs them before anything opened the assistant.
// A queue that refused the work leaves the load to be asked for again.
func (state *State) aiLoadSettingsOnce() {
	cfg := &state.ai.cfg
	if state.ai.storeTried || cfg.loadPosted {
		return
	}
	cfg.loadPosted = state.aiPost(func(s *State) {
		s.ai.cfg.loadPosted = false
		if !s.aiSettingsVisible() {
			return
		}
		switch s.settingsCategory {
		case settingsAssistant, settingsMCP:
			s.aiSettingsOpened()
		default:
			if strings.TrimSpace(s.settings.search.String()) != "" {
				// Search needs the provider rows without opening either page.
				_, _ = s.aiStore()
			}
		}
	})
}

// paintAISettingsHead queues the first load of the stored choices and shows why
// the last change could not be stored.
func (state *State) paintAISettingsHead(page *settingsPage) {
	cfg := &state.ai.cfg
	// A page restored at startup is painted before it was opened; load the
	// choices off the paint path.
	state.aiLoadSettingsOnce()

	if cfg.notice != "" {
		ui.Text(cfg.notice).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(state.pal.danger).LineHeight(20).MarginSides(-4, 4, 8, 4)
	}
}

func (state *State) paintAIProviders(page *settingsPage) {
	const actionWidth, actionHeight = 32, 26
	pal, m := state.pal, state.messages.AISettings
	providers := state.ai.providers
	if state.ai.storeErr != nil {
		page.group(m.ProvidersTitle, func() {
			page.aiText(settingsRowHeight, fmt.Sprintf(m.StoreErrorFmt, state.ai.storeErr.Error()), metrics.FontSizeS, gfx.WeightRegular, pal.danger)
		})
		return
	}
	count := min(len(providers), aiMaxProviderRows)
	selected, hasSelected := state.aiSelectedProvider()
	activeProvider, _ := state.aiDefaultModel()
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
			// The row is the pointer target of its own area, but its controls sit
			// inside it: its hit is declared on the row
			// itself, before its children paint, so a press on one of them is theirs
			// (a later hit wins at a point). A deferred page hit would be painted over
			// them and swallow their presses.
			row := ui.Column().MinHeight(aiProviderRowHeight)
			row.HitWith(hitAISetProviderRow.At(index), provider.Name, gfx.HitOptions{Role: gfx.RoleButton, Selected: isSelected})
			row.Children(func() {
				ui.Row().Grow(1).MarginSides(4, 6, 4, 6).PadX(12).Gap(18).Items(ui.Center).Background(background).Radius(radius.control).Children(func() {
					ui.Row().Grow(1).Shrink(1).Gap(12).Items(ui.Center).Children(func() {
						ui.Icon(aiProviderIcon(provider)).Size(20, 20).Color(nameColor).Shrink(0)
						ui.Column().Grow(1).Shrink(1).Children(func() {
							ui.Text(provider.Name).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(nameColor)
							ui.Text(state.aiProviderMeta(provider)).FontSize(metrics.FontSizeS).Color(pal.muted)
						})
					})
					ui.Row().Gap(8).Items(ui.Center).Shrink(0).Children(func() {
						page.button(hitAISetProviderEdit.At(index), m.ProviderEdit, aiButtonOutline, false).
							Icon(lucideIcons[iconPencil]).IconOnly().Size(actionWidth, actionHeight).Tooltip(m.ProviderEdit)
						inUse := provider.ID == activeProvider
						useLabel, useStyle := m.ProviderUse, aiButtonOutline
						if inUse {
							useLabel, useStyle = m.ProviderInUse, aiButtonPrimary
						}
						disabled := !provider.Enabled || state.aiProviderModel(provider) == "" ||
							(inUse && provider.ID == state.ai.settings.defaultProvider)
						useID := hitAISetProviderUse.At(index)
						page.button(useID, useLabel, useStyle, disabled).
							HitWith(useID, useLabel, gfx.HitOptions{Role: gfx.RoleButton, Selected: inUse, Disabled: disabled}).
							Icon(lucideIcons[iconCheck]).IconOnly().Size(actionWidth, actionHeight).Tooltip(useLabel)
						page.button(hitAISetProviderDelete.At(index), m.ProviderDelete, aiButtonOutline, false).
							Icon(lucideIcons[iconTrash]).IconOnly().Size(actionWidth, actionHeight).Tooltip(m.ProviderDelete)
						page.switchSlot(hitAISetProviderSwitch.At(index), provider.Enabled, false, m.ProviderEnabled+" "+provider.Name)
					})
				})
			})
		}
		if len(providers) == 0 {
			page.hintRow(m.ProvidersEmpty)
		}
		footer := page.rowOf(aiFooterRowHeight).PadX(18).Gap(12)
		page.matchAnchor(m.ProviderAdd, footer, 0)
		footer.Children(func() {
			ui.Spacer()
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
	if cfg.modelErr != "" {
		return cfg.modelErr, true
	}
	if name := cfg.probeErrModel; name != "" {
		if res, ok := state.aiGetProbeResult(state.aiInspectedProviderID(), name); ok && res.Status == probe.StatusFailed {
			message := res.Error
			if res.TimedOut {
				message = m.ProbeTimedOut
			}
			return fmt.Sprintf("%s: %s", name, message), true
		}
	}
	switch {
	case cfg.fetched && cfg.fetchErr != "":
		return fmt.Sprintf(m.ModelsFailedFmt, cfg.fetchErr), true
	case cfg.fetched && cfg.fetchUnsupported:
		return m.CLIModelsUnsupported, false
	case cfg.fetched:
		if provider, ok := state.aiSelectedProvider(); ok && store.IsCLIKind(provider.Kind) {
			if cfg.fetchCount > 0 {
				return fmt.Sprintf(m.CLIModelsFetchedFmt, cfg.fetchCount), false
			}
			return m.CLIModelsNote, false
		}
		return fmt.Sprintf(m.ModelsFetchedFmt, cfg.fetchCount), false
	}
	return "", false
}

func (state *State) paintAIModels(page *settingsPage) {
	pal, m := state.pal, state.messages.AISettings
	cfg := &state.ai.cfg
	provider, ok := state.aiSelectedProvider()
	if state.ai.storeErr != nil || !ok {
		page.group(m.ModelsTitle, func() {
			page.hintRow(m.ModelsNoProvider)
		})
		return
	}
	total, enabled := state.aiModelsOf(provider.ID)
	status, failed := state.aiModelsStatus()
	page.group(m.ModelsTitle, func() {
		// Which provider, what it holds, and the probe & fetch buttons.
		fetchLabel := m.ModelsRefresh
		description := fmt.Sprintf(m.ModelsDescFmt, total, enabled)
		if !provider.ModelsRefreshedAt.IsZero() {
			description = fmt.Sprintf(m.ModelsDescRefreshedFmt, total, enabled, provider.ModelsRefreshedAt.Local().Format("2006-01-02 15:04:05"))
		}
		if cfg.fetch != nil {
			fetchLabel, description = m.ModelsCancel, m.ModelsFetching
		} else if cfg.probeCancel != nil && cfg.probingProvider == provider.ID && cfg.probingModel == "" {
			description = fmt.Sprintf(m.ModelsProbingFmt, cfg.probeProgress[0], cfg.probeProgress[1])
		}
		probeLabel := m.ModelsProbeAll
		if cfg.probeCancel != nil && cfg.probingProvider == provider.ID && cfg.probingModel == "" {
			probeLabel = m.ModelsProbeCancel
		}
		page.aiFrameAt(settingsModelsAnchor, settingsRowHeight, fmt.Sprintf(m.ModelsOfFmt, provider.Name), description, pal.muted, func() {
			ui.Row().Gap(8).Items(ui.Center).Shrink(0).Children(func() {
				probeButton := page.button(hitAISetModelProbeAll, probeLabel, aiButtonOutline, total == 0)
				if probeLabel == m.ModelsProbeAll {
					probeButton.Tooltip(m.ModelsProbeTip)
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
			search := page.rowOf(46).PadX(18).Gap(10)
			page.matchAnchor(m.ModelSearchPH, search, 0)
			search.Children(func() {
				state.declareAIModelSearchField()
			})
			if query := state.aiModelSearchQuery(); query != cfg.modelSearchLast {
				cfg.modelSearchLast = query
				cfg.modelsExpanded = false
			}

			filterName, sortName := state.aiModelFilterName(provider.ID), state.aiModelSortName()
			filterChoices, sortChoices := aiModelFilterChoices[:], aiModelSortChoices[:]
			filterWidth, sortWidth, stacked := state.aiModelControlsLayout(page, provider.ID)
			state.ai.cfg.modelsStacked = stacked

			declareFilter := func() {
				choice := ui.Choice(&cfg.modelFilter, filterChoices, filterName).Width(filterWidth)
				if choice.Changed() {
					cfg.modelsExpanded = false
					state.aiSettingsChanged()
				}
			}
			declareSort := func() {
				ui.Row().Gap(aiModelSortLabelGap).Items(ui.Center).Children(func() {
					ui.Text(m.ModelSortLabel).FontSize(metrics.FontSizeM).Color(pal.muted).Shrink(0).
						LabelFor(hitAISetModelSort)
					sortSel := ui.Select(&cfg.modelSort, sortChoices, sortName, ui.WithID(hitAISetModelSort)).
						Label(m.ModelSortLabel).Width(sortWidth)
					if sortSel.Changed() {
						state.aiSettingsChanged()
					}
				})
			}
			if !stacked {
				row := page.rowOf(46).PadX(18).Gap(10)
				page.matchAnchor(m.ModelSortLabel, row, 0)
				row.Children(func() {
					ui.Row().Grow(1).Gap(aiModelFilterSortGap).Items(ui.Center).Children(func() {
						declareFilter()
						ui.Spacer()
						declareSort()
					})
				})
			} else {
				// Stacked, each row is found by what it holds: the filter by its
				// choices, the sort by its name.
				filter := page.rowOf(46).PadX(18).Gap(10)
				page.matchAnchor(settingsModelFilterAnchor, filter, 0)
				filter.Children(declareFilter)
				sort := page.rowOf(46).PadX(18).Gap(10)
				page.matchAnchor(m.ModelSortLabel, sort, 0)
				sort.Children(declareSort)
			}
		}
		filteredModels := state.aiFilteredModels(provider.ID)
		filteredTotal := len(filteredModels)
		shown := filteredTotal
		if !cfg.modelsExpanded {
			shown = min(shown, aiModelPreviewSize)
		}
		if filteredTotal == 0 && total > 0 {
			emptyText := m.ModelsEmpty
			if cfg.modelSearchLast != "" {
				emptyText = m.ModelsSearchEmpty
			}
			page.aiText(aiModelRowHeight, emptyText, metrics.FontSizeS, gfx.WeightRegular, pal.muted)
		}
		const modelActionWidth, modelActionHeight = 32, 26
		selectedModel := state.aiProviderModel(provider)
		for row := 0; row < shown; row++ {
			model := filteredModels[row]
			isDefault := model.Name == selectedModel
			nameColor := pal.text
			nameWeight := gfx.WeightRegular
			if isDefault {
				nameWeight = gfx.WeightMedium
			} else if !model.Enabled {
				nameColor = pal.muted
			}
			res, hasRes := state.aiGetProbeResult(provider.ID, model.Name)
			isProbing := state.aiIsProbing(provider.ID, model.Name)

			page.rowOf(aiModelRowHeight).PadX(18).Gap(10).Children(func() {
				label := state.aiModelLabel(store.IsCLIKind(provider.Kind), model)
				description := ""
				if provider.Kind == store.KindClaudeCLI && model.DisplayName != "" && !strings.EqualFold(model.Name, label) {
					description, label = label, model.Name
				}
				// Name and reasoning chip (left-aligned, clickable to configure reasoning effort)
				ui.Row().Grow(1).Gap(8).Items(ui.Center).Children(func() {
					ui.Text(label).FontSize(metrics.FontSizeM).Weight(nameWeight).Color(nameColor).Ellipsis().EllipsisTooltip(true).Shrink(1).MarginSides(0, 4, 0, 0)
					if description != "" {
						ui.Text(description).FontSize(metrics.FontSizeS).Color(pal.muted).Ellipsis().Shrink(1)
					}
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
					reasoningBox := ui.Row().Height(20).PadX(8).Center().Radius(10).Background(chipBg)
					page.hitOn(reasoningBox, hitAISetModelReasoning.At(row), chipText, gfx.HitOptions{Role: gfx.RoleButton})
					reasoningBox.Children(func() {
						ui.Text(chipText).FontSize(metrics.FontSizeS).Color(chipTextColor).Weight(chipWeight)
					})
				})

				ui.Row().Gap(6).Items(ui.Center).Shrink(0).Children(func() {
					probeText, probeColor := "", pal.muted
					switch {
					case isProbing:
						probeText = m.ModelProbing
					case hasRes && res.Status == probe.StatusSuccess:
						ms := res.Latency.Milliseconds()
						probeText, probeColor = fmt.Sprintf("✓ %dms", ms), pal.success
						if ms >= 2500 {
							probeColor = pal.danger
						} else if ms >= 800 {
							probeColor = pal.warning
						}
					case hasRes && res.TimedOut:
						probeText, probeColor = "✗ "+m.ProbeTimedOut, pal.danger
					case hasRes && res.Status == probe.StatusFailed:
						probeText, probeColor = "✗ "+m.ModelProbeFailed, pal.danger
					case hasRes && res.Status == probe.StatusSkipped:
						probeText = m.ModelProbeSkipped
					}
					if probeText != "" {
						ui.Text(probeText).FontSize(metrics.FontSizeS).Color(probeColor)
					}
					page.button(hitAISetModelProbe.At(row), m.ModelProbe, aiButtonOutline, isProbing).
						Icon(lucideIcons[iconGauge]).IconOnly().Size(modelActionWidth, modelActionHeight).Tooltip(m.ModelProbeTip)
					if isDefault {
						page.button(hitAISetModelUse.At(row), m.ModelDefault, aiButtonPrimary, true).
							HitWith(hitAISetModelUse.At(row), m.ModelDefault, gfx.HitOptions{Role: gfx.RoleButton, Disabled: true, Selected: true}).
							Icon(lucideIcons[iconCheck]).IconOnly().Size(modelActionWidth, modelActionHeight).Tooltip(m.ModelDefault)
					} else {
						page.button(hitAISetModelUse.At(row), m.ModelUse, aiButtonOutline, false).
							Icon(lucideIcons[iconCheck]).IconOnly().Size(modelActionWidth, modelActionHeight).Tooltip(m.ModelUse)
					}
					deleteHint := m.ModelDelete
					switch {
					case !model.Manual:
						deleteHint = m.ModelDeleteManualOnly
					case isDefault:
						deleteHint = m.ModelDeleteInUse
					}
					deleteDisabled := !model.Manual || isDefault || isProbing
					deleteStyle := aiButtonDanger
					if deleteDisabled {
						deleteStyle = aiButtonOutline
					}
					deleteButton := page.button(hitAISetModelDelete.At(row), m.ModelDelete, deleteStyle, deleteDisabled).
						Icon(lucideIcons[iconTrash]).IconOnly().Size(modelActionWidth, modelActionHeight).Tooltip(deleteHint)
					if deleteDisabled {
						deleteButton.Opacity(0.6)
					}
				})
				page.switchSlot(hitAISetModelSwitch.At(row), model.Enabled || isDefault, isDefault, m.ModelEnabled+" "+model.Name)
			})
		}
		if filteredTotal > aiModelPreviewSize {
			label, glyph := m.ModelExpandAll, iconChevronDown
			if cfg.modelsExpanded {
				label, glyph = m.ModelCollapse, iconChevronUp
			}
			expand := page.rowOf(aiModelExpandRowHeight).PadX(18).Center()
			page.matchAnchor(label, expand, 0)
			expand.Children(func() {
				page.button(hitAISetModelsExpand, label, aiButtonOutline, false).Icon(lucideIcons[glyph])
			})
		}

		// A model can be added by name, for providers that do not list theirs.
		add := page.rowOf(aiAddRowHeight).PadX(18).Gap(10)
		page.matchAnchor(m.ModelAdd, add, 0)
		add.Children(func() {
			state.declareAIModelField()
			page.button(hitAISetModelAdd, m.ModelAdd, aiButtonOutline, false)
		})
	})
}

// The gaps of the models' filter and sort: between the two, and between the
// sort's label and its select.
const aiModelFilterSortGap, aiModelSortLabelGap = 12, 6

// aiModelFilterName names a models filter choice, with the counts of the
// provider's models the model search leaves.
func (state *State) aiModelFilterName(providerID string) func(aiModelFilter) string {
	m := state.messages.AISettings
	total, enabled := state.aiModelCounts(providerID)
	return func(filter aiModelFilter) string {
		switch filter {
		case aiModelFilterEnabled:
			return fmt.Sprintf("%s (%d)", m.ModelFilterEnabled, enabled)
		case aiModelFilterInUse:
			return m.ModelDefault
		default:
			return fmt.Sprintf("%s (%d)", m.ModelFilterAll, total)
		}
	}
}

// aiModelSortName names a models sort choice.
func (state *State) aiModelSortName() func(aiModelSort) string {
	m := state.messages.AISettings
	return func(s aiModelSort) string {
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
}

// aiModelControlsLayout is the width of the models' filter and sort on a page
// this wide, and whether the two stack on rows of their own. Both controls
// keep the room their labels need: the sort select's natural width is its
// widest value plus the select's own chrome, and when the two do not fit on
// one row they stack, instead of one squeezing the other.
func (state *State) aiModelControlsLayout(page *settingsPage, providerID string) (filterWidth, sortWidth float32, stacked bool) {
	m := state.messages.AISettings
	sortName := state.aiModelSortName()
	availWidth := max(page.width-36, 0)
	filterWidth = min(settingsChoiceWidth(page, aiModelFilterChoices[:], state.aiModelFilterName(providerID)), availWidth)
	canvas := page.canvas()
	var widestSort float32
	for _, s := range aiModelSortChoices {
		widestSort = max(widestSort, canvas.TextWidthWeight(sortName(s), metrics.FontSizeM, gfx.WeightRegular))
	}
	sortLabelWidth := canvas.TextWidthWeight(m.ModelSortLabel, metrics.FontSizeM, gfx.WeightRegular)
	sortWidth = min(widestSort+style.SelectDefaultWidth(metrics), max(availWidth-sortLabelWidth-aiModelSortLabelGap, 0))
	stacked = filterWidth+aiModelFilterSortGap+sortLabelWidth+aiModelSortLabelGap+sortWidth > availWidth
	return filterWidth, sortWidth, stacked
}

// noteAIModelsStacked records, on every paint of Settings, whether the
// selected provider's models filter and sort stack at this page's width: the
// search's index tells the stacked rows apart, and is built while another
// category shows.
func (state *State) noteAIModelsStacked(page *settingsPage) {
	provider, ok := state.aiSelectedProvider()
	if !ok || state.ai.storeErr != nil {
		return
	}
	if total, _ := state.aiModelsOf(provider.ID); total == 0 {
		return
	}
	_, _, state.ai.cfg.modelsStacked = state.aiModelControlsLayout(page, provider.ID)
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
	cfg.mcpListenHostInput.Restrict(printableLine, 64)
	cfg.agentCmdInput.Restrict(printableLine, 4096)
	cfg.modelSearchField.Bind(&cfg.modelSearch)
	cfg.modelField.Bind(&cfg.modelInput)
	cfg.mcpPortField.Bind(&cfg.mcpPortInput)
	cfg.mcpListenHostField.Bind(&cfg.mcpListenHostInput)
	cfg.agentCmdField.Bind(&cfg.agentCmdInput)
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
func (state *State) declareAIModelSearchField() ui.Box {
	state.bindAIInputFields()
	cfg := &state.ai.cfg
	m := state.messages.AISettings
	field := ui.TextField(&cfg.modelSearchField, m.ModelSearchPH, m.ModelSearchPH, ui.WithID(hitAISetModelSearch)).
		Icon(lucideIcons[iconSearch]).Grow(1).MinWidth(40).Height(32)
	if cfg.modelSearch.RuneCount() > 0 {
		field = field.Action(lucideIcons[iconClose], state.messages.SearchClear)
		if field.ActionClicked() {
			cfg.modelSearch = newModelSearch()
			cfg.modelSearchLast = ""
			cfg.modelsExpanded = false
		}
	}
	return field
}

// declareAIModelField declares the field a model is added by name in.
func (state *State) declareAIModelField() ui.Box {
	state.bindAIInputFields()
	m := state.messages.AISettings
	return ui.TextField(&state.ai.cfg.modelField, m.ModelAddPH, m.ModelAddPH, ui.WithID(hitAISetModelInput)).
		Grow(1).MinWidth(40).Height(32)
}

// declareAIStepsField declares the step count between its − and + buttons,
// bound to the editor the application reads. While the field has the keyboard
// it opens an edit seeded with the stored count and selected whole, so typing
// replaces the number.
func (state *State) declareAIStepsField() ui.Box {
	cfg := &state.ai.cfg
	state.bindAIInputFields()
	focused := false
	if canvas := ui.Canvas(); canvas != nil {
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
	return ui.TextField(&cfg.stepsField, state.messages.AISettings.MaxSteps, "", ui.WithID(hitAISetStepsValue)).
		Size(aiStepsValueWidth, 32)
}

func (state *State) declareAIMCPPortField() ui.Box {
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
	return ui.TextField(&cfg.mcpPortField, m.MCPPortAutomatic, m.MCPPort, ui.WithID(hitAISetMCPPort)).
		Size(96, 32)
}

func (state *State) declareAIMCPListenHostField() ui.Box {
	cfg := &state.ai.cfg
	state.bindAIInputFields()
	if !cfg.mcpListenHostEditing {
		stored := state.ai.settings.mcpListenHost
		if cfg.mcpListenHostInput.String() != stored {
			cfg.mcpListenHostInput.SetSelection(text.Range{Start: 0, End: cfg.mcpListenHostInput.RuneCount()})
			cfg.mcpListenHostInput.Insert(stored)
		}
	}
	m := state.messages.AISettings
	return ui.TextField(&cfg.mcpListenHostField, defaultForwardBindAddress, m.MCPListenHost, ui.WithID(hitAISetMCPListenHost)).
		Size(160, 32)
}

func (state *State) aiMCPListenHostExposed() bool {
	host := state.ai.settings.mcpListenHost
	if state.ai.cfg.mcpListenHostEditing {
		host = strings.TrimSpace(state.ai.cfg.mcpListenHostInput.String())
	}
	return mcpListenHostExposed(host)
}

func (state *State) aiMCPRemoteHostChoices() []string {
	host := mcpEffectiveListenHost(state.ai.settings.mcpListenHost)
	if state.ai.cfg.mcpListenHostEditing {
		if parsed, err := parseMCPListenHost(state.ai.cfg.mcpListenHostInput.String()); err == nil {
			host = mcpEffectiveListenHost(parsed)
		}
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsUnspecified() {
		return nil
	}
	return state.ai.mcpRemoteHostChoices(host, ip)
}

func (state *State) aiMCPRemoteHostLabel(host string) string { return host }

func (state *State) declareAIMCPRemoteHostSelect() {
	choices := state.aiMCPRemoteHostChoices()
	if len(choices) == 0 {
		return
	}
	cfg := &state.ai.cfg
	if !cfg.mcpRemoteHostChoiceReady || cfg.mcpRemoteHostChoiceSetting != state.ai.settings.mcpRemoteHost {
		cfg.mcpRemoteHostChoice = state.ai.settings.mcpRemoteHost
		cfg.mcpRemoteHostChoiceSetting = state.ai.settings.mcpRemoteHost
		cfg.mcpRemoteHostChoiceReady = true
	}
	selected := &cfg.mcpRemoteHostChoice
	if !slices.Contains(choices, *selected) {
		*selected = choices[0]
		fallback := *selected
		ui.After(func() { state.aiPut("ai.mcp.remote_host", fallback) })
	}
	combo := ui.Combobox(selected, choices, state.aiMCPRemoteHostLabel, state.messages.AISettings.MCPRemoteHost).
		Width(220).
		Hit(hitAISetMCPRemoteHost, state.messages.AISettings.MCPRemoteHost)
	if combo.Changed() && *selected != state.ai.settings.mcpRemoteHost {
		state.aiPut("ai.mcp.remote_host", *selected)
	}
}

func (state *State) aiMCPListenHostWarning() string {
	host := state.ai.settings.mcpListenHost
	if state.ai.cfg.mcpListenHostEditing {
		host = strings.TrimSpace(state.ai.cfg.mcpListenHostInput.String())
	}
	if !mcpListenHostExposed(host) {
		return ""
	}
	m := state.messages.AISettings
	parts := []string{m.MCPListenHostWarning}
	if state.ai.settings.allowRemoteMaster {
		parts = append(parts, m.MCPListenHostMasterAllowedNote)
		parts = append(parts, m.MCPRemoteMasterWarning)
	} else {
		parts = append(parts, m.MCPRemoteMasterDesc)
		if ip := net.ParseIP(mcpEffectiveListenHost(host)); ip != nil && !ip.IsUnspecified() {
			parts = append(parts, m.MCPListenHostSpecificIPNote)
		} else {
			parts = append(parts, m.MCPRemoteNamedTokenNote)
		}
	}
	if !state.ai.cfg.mcpListenHostEditing && state.aiMCPReady() {
		if remoteURL := state.aiMCPRemoteURL(); remoteURL != "" {
			parts = append(parts, fmt.Sprintf(m.MCPListenHostRemoteURLFmt, remoteURL))
		}
	}
	return strings.Join(parts, "\n")
}

func (state *State) paintAIBehaviour(page *settingsPage) {
	m := state.messages.AISettings
	settings := &state.ai.settings
	page.group(state.messages.SettingsSecChat, func() {
		lines := settings.contextLines
		settingsChoiceRow(page, m.ContextLines, m.ContextLinesDesc, &lines, aiContextChoices[:], state.aiContextLabel,
			func() { state.aiPut("ai.context_lines", strconv.Itoa(lines)) }, nil)
		text := settings.maxTextBytes >> 20
		settingsChoiceRow(page, m.AttachmentTextLimit, m.AttachmentTextLimitDesc, &text, aiTextLimitChoices[:], aiTextLimitLabel,
			func() { state.aiPut("ai.attachment_text_mib", strconv.Itoa(text)) }, nil)
		// The send key is a plain select over the two keys: it changes how the
		// message box reads Enter, not what the assistant does.
		sendKey := settings.sendKey
		settingsSelectRow(page, m.SendKey, "", &sendKey, settingsAISendKeyChoices[:], state.settingsAISendKeyLabel, nil,
			func() { state.aiPut("ai.send_key", sendKey.String()) })
	})
}

// paintAIHistory is the group of the saved conversations.
func (state *State) paintAIHistory(page *settingsPage) {
	pal, m := state.pal, state.messages.AISettings
	settings := &state.ai.settings
	description, color := m.ClearHistoryDesc, pal.muted
	switch {
	case state.ai.run != nil:
		description = m.ClearHistoryBusy
	case state.ai.cfg.clearedDone:
		description, color = m.ClearHistoryDone, pal.success
	}
	page.group(state.messages.SettingsSecHistory, func() {
		page.aiFrame(settingsRowHeight, m.History, m.HistoryDesc, pal.muted, func() { page.switchSlot(hitAISetHistory, settings.keepHistory, false, m.History) })
		page.aiFrame(settingsRowHeight, m.ClearHistory, description, color, func() {
			page.button(hitAISetClearHistory, m.ClearHistory, aiButtonDanger, state.ai.run != nil)
		})
	})
}

// paintAISafety is AI › Permissions & safety: what the assistant may run on
// its own, and what it is not shown.
func (state *State) paintAISafety(page *settingsPage) {
	pal, m := state.pal, state.messages.AISettings
	settings := &state.ai.settings
	page.group(state.messages.SettingsSecRun, func() {
		risk := settings.autoUpTo
		settingsChoiceRow(page, m.AutoRun, m.AutoRunDesc, &risk, aiRiskChoices[:], state.aiRiskLabel,
			func() { state.aiPut("ai.auto_up_to", aiRiskSetting(risk)) }, nil)
		steps := settings.maxSteps
		page.lineWith(m.MaxSteps, m.MaxStepsDesc, aiStepsControlWidth, func() {
			ui.Row().Gap(6).Shrink(0).Items(ui.Center).Children(func() {
				page.button(hitAISetStepsMinus, "−", aiButtonOutline, steps <= aiStepsMin)
				state.declareAIStepsField()
				page.button(hitAISetStepsPlus, "+", aiButtonOutline, steps >= aiStepsMax)
			})
		})
		state.paintAITargetLimit(page)
	})
	page.group(state.messages.SettingsSecPrivacy, func() {
		page.aiFrame(settingsRowHeight, m.Redact, m.RedactDesc, pal.muted, func() { page.switchSlot(hitAISetRedact, settings.redact, false, m.Redact) })
	})
}

// paintAIMCP is the MCP page in the order a reader sets external access up:
// whether it is on, how a client connects, what it may do, what it may reach
// without Motty open, the HTTP service's details and the agents' activity.
func (state *State) paintAIMCP(page *settingsPage) {
	pal, m := state.pal, state.messages.AISettings
	settings := &state.ai.settings

	endpoint := m.MCPOff
	if settings.mcpEnabled {
		endpoint = m.MCPNotRunning
		if remoteURL := state.aiMCPRemoteURL(); remoteURL != "" {
			endpoint = remoteURL
		} else if url := state.aiMCPURL(); url != "" {
			endpoint = url
		}
	}
	endpointColor := pal.muted
	if settings.mcpEnabled && state.ai.mcpError != "" {
		endpoint = fmt.Sprintf(m.MCPListenFailedFmt, state.ai.mcpError)
		endpointColor = pal.danger
	}
	ready := state.aiMCPReady()
	configReady := state.aiMCPConfigReady()

	// The switch is the HTTP service's, and says what it is doing now: off,
	// running at its address, or why it could not start. The standalone server
	// a client starts needs no switch here. The status takes the lines it needs.
	page.group(m.MCPHTTPTitle, func() {
		status := m.MCPOff
		if settings.mcpEnabled {
			status = endpoint
			if ready {
				status = fmt.Sprintf(m.MCPRunningFmt, endpoint)
			}
		}
		page.mcpFrame(m.MCPEnable, m.MCPEnableDesc+"\n"+status, endpointColor, func() {
			page.switchSlot(hitAISetMCPEnabled, settings.mcpEnabled, false, m.MCPEnable)
		})
	})

	// One client configuration at a time: through the running Motty's HTTP
	// service, or a server the client starts itself.
	page.group(m.MCPSecConnect, func() {
		if browserPlatform() {
			state.paintAIMCPConfig(page, endpoint, state.aiMCPConfigPreviewReady(), state.aiMCPConfigPreviewCopyReady())
			return
		}
		via := &state.ai.cfg.mcpVia
		// The long names fit a wide page; a narrow one says only HTTP and stdio.
		state.mcpViaShort = page.width < 640
		// Which configuration is shown is a view of this page, not a setting.
		// What each way means takes as many lines as it needs, under the
		// choice, rather than the two a row's description is cut to.
		settingsChoiceRow(page, m.MCPSecConnectVia, "", via, mcpViaChoices[:], state.mcpViaLabel, func() {}, nil)
		ui.Column().FillWidth().PadSides(0, 18, 12, 18).Children(func() {
			ui.Wrap(state.mcpViaDescription(*via)).FontSize(metrics.FontSizeS).Color(pal.muted)
		})
		if *via == mcpViaStdio {
			page.mcpFrame(m.AgentCommandPath, m.AgentCommandPathDesc, pal.muted, func() {
				state.declareAIAgentCommandField()
			})
			page.separator()
			state.paintMCPConfigBlock(page, aiMCPConfigView{
				title: m.MCPConfig, description: m.AgentConfigDesc,
				client: &state.ai.cfg.agentClient, agent: true,
				copyID: hitAISetAgentCopy, previewReady: true, copyReady: true,
				preview: state.aiAgentPreview(),
				lines:   &state.ai.cfg.agentPreviewLines,
			})
			return
		}
		configStatus := endpoint
		if ready && !configReady {
			configStatus = m.MCPListenHostSpecificIPNote
		}
		state.paintAIMCPConfig(page, configStatus, state.aiMCPConfigPreviewReady(), state.aiMCPConfigPreviewCopyReady())
	})

	// The two ways in have their own permissions, side by side so neither is
	// taken for the other.
	page.group(m.MCPSecPermissions, func() {
		mode := settings.mcpMode
		settingsChoiceRow(page, m.MCPMode, m.MCPModeDesc, &mode, aiMCPModeChoices[:], state.aiMCPModeLabel,
			func() { state.applyAIMCPMode(mode) }, nil)
		if settings.mcpMode == gate.ModeAllowAll {
			page.mcpAccessWarning(m.MCPAllowAllWarning)
		}
		if browserPlatform() {
			return
		}
		agentMode := settings.agentMode
		settingsChoiceRow(page, m.AgentMode, m.AgentModeDesc, &agentMode, aiAgentModeChoices[:], state.aiAgentModeLabel,
			func() { state.applyAIAgentMode(agentMode) }, nil)
		if settings.agentMode == gate.ModeAllowAll {
			page.mcpAccessWarning(m.AgentAllowAllWarning)
		}
		page.mcpHostTerminals(ready)
	})

	page.group(m.MCPSecScope, func() {
		choices := agentHostModeChoices[:]
		controlWidth := max(min(float32(300), max(float32(190), page.width*0.40)), settingsChoiceWidth(page, choices, state.agentHostModeLabel))
		controlWidth = min(controlWidth, max(page.width-60, 0))
		page.mcpAgentHostsFrame(controlWidth)
		if !browserPlatform() {
			state.paintAgentTransferRoots(page)
		}
	})

	page.group(m.MCPSecService, func() {
		if !browserPlatform() {
			listenHostDescription, listenHostColor := m.MCPListenHostDesc, pal.muted
			if state.ai.cfg.mcpListenHostError {
				listenHostDescription, listenHostColor = m.MCPListenHostInvalidRow, pal.danger
			}
			page.mcpFrame(m.MCPListenHost, listenHostDescription, listenHostColor, func() {
				state.declareAIMCPListenHostField()
			})
			if choices := state.aiMCPRemoteHostChoices(); len(choices) > 1 {
				page.mcpFrame(m.MCPRemoteHost, m.MCPRemoteHostDesc, pal.muted, func() {
					state.declareAIMCPRemoteHostSelect()
				})
			}
			page.mcpFrame(m.MCPRemoteMaster, m.MCPRemoteMasterDesc, pal.muted, func() {
				page.switchSlot(hitAISetMCPRemoteMaster, settings.allowRemoteMaster, false, m.MCPRemoteMaster)
			})
			if warning := state.aiMCPListenHostWarning(); warning != "" {
				page.mcpAccessWarning(warning)
			}
			portDescription, portColor := m.MCPPortDesc, pal.muted
			if state.ai.cfg.mcpPortError {
				portDescription, portColor = m.MCPPortInvalidRow, pal.danger
			}
			page.mcpFrame(m.MCPPort, portDescription, portColor, func() {
				state.declareAIMCPPortField()
			})
		}
		page.mcpFrame(m.MCPEndpoint, endpoint, endpointColor, func() {
			page.mcpCopyButton(hitAISetMCPCopyURL, m.MCPCopyURL, !state.aiMCPConfigPreviewReady())
		})
		description, color := m.MCPTokenDesc, pal.muted
		if state.ai.cfg.tokenReset {
			description, color = m.MCPResetDone, pal.success
		}
		page.mcpFrame(m.MCPToken, description, color, func() {
			// Web MCP has one credential; the desktop service also offers scoped
			// named-client tokens.
			if page.width < 500 {
				ui.Column().Gap(8).Children(func() {
					if browserPlatform() {
						page.mcpCopyButton(hitAISetMCPCopyToken, m.MCPCopyToken, !ready)
					} else {
						page.mcpCopyButton(hitAISetMCPCopyToken, m.MCPCopyMasterToken, !configReady)
						if state.aiMCPReady() && state.aiMCPListenHostExposed() {
							page.button(hitAISetMCPCreateClientToken, m.MCPCreateClientToken, aiButtonOutline, false)
						}
					}
					page.button(hitAISetMCPReset, m.MCPReset, aiButtonOutline, browserPlatform() && !ready)
				})
				return
			}
			ui.Row().Gap(8).Children(func() {
				if browserPlatform() {
					page.mcpCopyButton(hitAISetMCPCopyToken, m.MCPCopyToken, !ready)
				} else {
					page.mcpCopyButton(hitAISetMCPCopyToken, m.MCPCopyMasterToken, !configReady)
					if state.aiMCPReady() && state.aiMCPListenHostExposed() {
						page.button(hitAISetMCPCreateClientToken, m.MCPCreateClientToken, aiButtonOutline, false)
					}
				}
				page.button(hitAISetMCPReset, m.MCPReset, aiButtonOutline, browserPlatform() && !ready)
			})
		})
		if !browserPlatform() {
			state.paintDesktopMCPTransferRoot(page)
		}
	})

	if !browserPlatform() {
		page.group(m.MCPNamedClients, func() {
			state.paintHTTPClients(page)
		})
	}

	state.paintAIAgentActivity(page)
}

func (page *settingsPage) mcpAccessWarning(message string) {
	ui.Column().PadSides(0, 18, 12, 18).Children(func() {
		ui.Wrap(message).FontSize(metrics.FontSizeS).Color(page.state.pal.danger)
	})
}

// declareAIDialogs declares the assistant's open dialog in the window page.
// The section's controls keep their identities and visuals; the dialog shell,
// its fields, its choices and its buttons are the page's.
func (state *State) declareAIDialogs() {
	if !state.aiSettingsVisible() {
		return
	}
	cfg := &state.ai.cfg
	switch cfg.dialog {
	case aiDialogCLILogin:
		state.declareAICLILogin()
	case aiDialogProvider:
		state.declareAIProviderFormDialog()
	case aiDialogDelete, aiDialogClear, aiDialogCLIConfirm, aiDialogMCPAllowAll, aiDialogMCPRemoteMaster, aiDialogAgentAllowAll:
		title, body, action := state.aiConfirmTexts()
		state.declareAIConfirm(title, body, action)
	case aiDialogImport:
		state.declareAIImport()
	case aiDialogRouteRule:
		state.routeRuleDialog()
	case aiDialogProbe:
		state.declareAIProbe()
	case aiDialogModelReasoning:
		state.declareAIReasoning()
	case aiDialogHTTPClient:
		state.declareHTTPClientDialog()
	case aiDialogHTTPClientToken:
		state.declareHTTPClientTokenDialog()
	case aiDialogHTTPClientRevoke:
		title, body, action := state.httpClientRevokeTexts()
		state.declareAIConfirm(title, body, action)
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
	case aiDialogCLIConfirm:
		return m.CLIAuthReplaceTitle, m.CLIAuthReplaceBody, m.CLIAuthReplaceConfirm
	case aiDialogMCPAllowAll:
		body := m.MCPAllowAllBody
		if cfg.notice != "" {
			body += "\n\n" + cfg.notice
		}
		return m.MCPAllowAllTitle, body, m.MCPAllowAllConfirm
	case aiDialogMCPRemoteMaster:
		body := m.MCPRemoteMasterBody
		if cfg.notice != "" {
			body += "\n\n" + cfg.notice
		}
		return m.MCPRemoteMasterTitle, body, m.MCPRemoteMasterConfirm
	case aiDialogAgentAllowAll:
		body := m.AgentAllowAllBody
		if cfg.notice != "" {
			body += "\n\n" + cfg.notice
		}
		return m.MCPAllowAllTitle, body, m.MCPAllowAllConfirm
	case aiDialogHTTPClientRevoke:
		return state.httpClientRevokeTexts()
	}
	return "", "", ""
}

// declareAIConfirm declares a destructive confirmation in the window page. The
// alert recipe has no ui.Dialog counterpart, so the confirm keeps its wording,
// its cancel emphasis and its destructive action on the dialog's footer. The
// dialog is as tall as its description and footer need.
func (state *State) declareAIConfirm(title, body, action string) {
	const width float32 = 480
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Description: body, Width: width,
		Layer: dialogLayer, Scope: dialogScope, NoClose: true,
		CloseID: hitAISetConfirmCancel,
	})
	dialog.Footer(func() {
		if ui.Button(state.messages.Cancel).Secondary().Shrink(0).AutoFocus().Clicked() {
			ui.After(func() { state.aiDialogClick(hitAISetConfirmCancel) })
		}
		if ui.Button(action).Danger().Shrink(0).Clicked() {
			ui.After(func() { state.aiDialogClick(hitAISetConfirmAction) })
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
func (state *State) declareAIProbe() {
	m := state.messages.AISettings
	const width float32 = 460
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.ProbeDialogTitle, Description: m.ProbeDialogDesc, Width: width,
		Layer: dialogLayer, Scope: dialogScope,
		CloseID: hitAISetFormClose,
	})
	dialog.Body(func() { state.declareAIProbeBody() })
	dialog.Footer(func() {
		if ui.Button(state.messages.Cancel).Secondary().Shrink(0).Clicked() {
			ui.After(func() { state.aiDialogClick(hitAISetFormCancel) })
		}
		if ui.Button(m.ProbeStartAction).Shrink(0).AutoFocus().Clicked() {
			ui.After(func() { state.aiDialogClick(hitAISetProbeStart) })
		}
	})
	if dialog.Dismissed() {
		state.aiCloseDialog()
	}
}

// aiReasoningDialogHasDefault reports whether the dialog offers a default-level
// choice for the model being edited: always in manual mode, and in auto mode
// when the model name identifies a reasoning model.
func (state *State) aiReasoningDialogHasDefault() bool {
	cfg := &state.ai.cfg
	switch cfg.reasoningMode {
	case 1:
		return true
	case 0:
		inferred := reasoning.InferReasoning(cfg.reasoningModelName)
		return inferred != nil && len(inferred.Levels) > 0
	}
	return false
}

// declareAIReasoning declares the model-reasoning dialog in the window page;
// its mode, preset, and default-level choices are page controls.
func (state *State) declareAIReasoning() {
	m, cfg := state.messages.AISettings, &state.ai.cfg
	modeHeight := float32(84)
	presetHeight := float32(0)
	if cfg.reasoningMode == 1 {
		presetHeight = 84
	}
	defaultHeight := float32(0)
	if state.aiReasoningDialogHasDefault() {
		defaultHeight = 84
	}
	bodyHeight := modeHeight + 4
	if presetHeight > 0 {
		bodyHeight += presetHeight + 10
	}
	if defaultHeight > 0 {
		bodyHeight += defaultHeight + 10
	}
	const width float32 = 520
	description := fmt.Sprintf("%s (%s)", m.ModelReasoningDesc, cfg.reasoningModelName)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.ModelReasoningTitle, Description: description, Width: width,
		Layer: dialogLayer, Scope: dialogScope,
		CloseID: hitAISetFormClose,
	})
	dialog.Body(func() { state.declareAIReasoningBody(bodyHeight) })
	dialog.Footer(func() {
		if ui.Button(state.messages.Cancel).Secondary().Shrink(0).Clicked() {
			ui.After(func() { state.aiDialogClick(hitAISetReasoningCancel) })
		}
		if ui.Button(m.ModelReasoningSave).Primary().Shrink(0).AutoFocus().Clicked() {
			ui.After(func() { state.aiDialogClick(hitAISetReasoningSave) })
		}
	})
	if dialog.Dismissed() {
		state.aiCloseDialog()
	}
}

// declareAIProbeBody declares the probe dialog's two choices. The concurrency
// and the timeout are the effective values, so their defaults show as chosen.
func (state *State) declareAIProbeBody() {
	pal, m, cfg := state.pal, state.messages.AISettings, &state.ai.cfg
	ui.Column().Height(aiProbeBodyHeight).PadSides(2, 4, 0, 4).Gap(10).Children(func() {
		ui.Text(m.ProbeConcurrency).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text)
		concurrency := state.aiProbeConcurrency()
		ui.Row().FillWidth().Children(func() {
			if ui.Choice(&concurrency, aiProbeConcChoices[:], aiProbeConcurrencyLabel).Fill().Changed() {
				cfg.probeConcurrency = concurrency
			}
		})
		ui.Text(m.ProbeTimeout).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text).MarginSides(0, 0, 6, 0)
		timeout := state.aiProbeTimeout()
		ui.Row().FillWidth().Children(func() {
			if ui.Choice(&timeout, aiProbeTimeoutChoices[:], aiProbeTimeoutLabel).Fill().Changed() {
				cfg.probeTimeout = timeout
			}
		})
	})
}

// declareAIReasoningBody declares the reasoning dialog: the mode, the effort
// preset while the mode gives the model a manual choice, and the default level
// the model uses when a conversation has no override.
func (state *State) declareAIReasoningBody(height float32) {
	pal, m, cfg := state.pal, state.messages.AISettings, &state.ai.cfg
	ui.Column().Height(height).PadSides(2, 4, 0, 4).Gap(10).Children(func() {
		ui.Text(m.ModelReasoningMode).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text)
		mode := cfg.reasoningMode
		ui.Row().FillWidth().Children(func() {
			if ui.Choice(&mode, aiReasoningModeChoices[:], state.aiReasoningModeLabel).Fill().Changed() {
				cfg.reasoningMode = mode
				switch mode {
				case 0:
					cfg.reasoningDefault = ""
					if inferred := reasoning.InferReasoning(cfg.reasoningModelName); inferred != nil && len(inferred.Levels) > 0 {
						cfg.reasoningDefault = aiAutoReasoningDefault(inferred, cfg.reasoningAutoDefault)
					}
				case 1:
					preset := &aiReasoningPresetConfigs[cfg.reasoningPreset]
					if !slices.Contains(preset.Levels, cfg.reasoningDefault) {
						cfg.reasoningDefault = preset.Default
					}
				}
			}
		})
		ui.Text(state.aiReasoningModeDescription(cfg.reasoningMode)).FontSize(metrics.FontSizeS).Color(pal.muted)
		if cfg.reasoningMode == 1 {
			ui.Text(m.ModelReasoningPreset).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text).MarginSides(0, 0, 10, 0)
			preset := cfg.reasoningPreset
			ui.Row().FillWidth().Children(func() {
				if ui.Choice(&preset, aiReasoningPresetChoices[:], state.aiReasoningPresetLabel).Fill().Changed() {
					cfg.reasoningPreset = preset
					next := &aiReasoningPresetConfigs[preset]
					if !slices.Contains(next.Levels, cfg.reasoningDefault) {
						cfg.reasoningDefault = next.Default
					}
				}
			})
			ui.Text(state.aiReasoningPresetDescription(cfg.reasoningPreset)).FontSize(metrics.FontSizeS).Color(pal.muted)
		}
		if !state.aiReasoningDialogHasDefault() {
			return
		}
		var levels []string
		if cfg.reasoningMode == 1 {
			levels = aiReasoningPresetConfigs[cfg.reasoningPreset].Levels
		} else if inferred := reasoning.InferReasoning(cfg.reasoningModelName); inferred != nil {
			levels = inferred.Levels
		}
		def := cfg.reasoningDefault
		if !slices.Contains(levels, def) {
			if inferred := reasoning.InferReasoning(cfg.reasoningModelName); inferred != nil {
				def = inferred.Default
			}
		}
		ui.Text(m.ModelReasoningDefault).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text).MarginSides(0, 0, 10, 0)
		ui.Row().FillWidth().Children(func() {
			if ui.Choice(&def, levels, state.aiReasoningEffortLabel).Fill().Changed() {
				cfg.reasoningDefault = def
			}
		})
	})
}

// aiPresetIcon is the mark of a preset in the form's select.
func aiPresetIcon(index int) gfx.Icon { return aiPresets[index].icon }
