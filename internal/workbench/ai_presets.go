package workbench

import (
	"net/url"
	"slices"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/ai/store"
	"motty/internal/i18n"
	"motty/internal/workbench/icons"
)

// aiPreset is a provider the add dialog can fill in: its name, which API it
// speaks and its address. The last entry is the custom one, which fills in
// nothing.
type aiPreset struct {
	label string
	icon  gfx.Icon
	kind  string
	url   string
	// modelsURL is where the provider lists its models when that address
	// differs from the one completions are sent to.
	modelsURL string
	// urlZH is the address for the Chinese interface when the vendor runs a
	// separate endpoint for mainland China.
	urlZH string
	// labelEN and labelTW are the name in the other interface languages, when it
	// is not the same as label.
	labelEN, labelTW string
	// badge is what a sponsored entry offers, in each interface language. A
	// badge makes the entry a sponsor: the picker lists sponsors in a column of
	// their own, beside the providers Motty supports itself, and the key row of
	// a form filled from the sponsor ends with the button that opens apiKeyURL,
	// where its readers get a key. Keep sponsors above the custom entry, which
	// stays last.
	badge, badgeEN, badgeTW string
	apiKeyURL               string
}

var aiPresets = [...]aiPreset{
	{label: "Claude", icon: icons.AiClaude, kind: store.KindAnthropic, url: "https://api.anthropic.com"},
	{label: "OpenAI", icon: icons.AiOpenai, kind: store.KindOpenAI, url: "https://api.openai.com/v1"},
	{label: "Gemini", icon: icons.AiGemini, kind: store.KindOpenAI, url: "https://generativelanguage.googleapis.com/v1beta/openai"},
	{label: "DeepSeek", icon: icons.AiDeepseek, kind: store.KindOpenAI, url: "https://api.deepseek.com/v1"},
	{label: "Kimi", icon: icons.AiKimi, kind: store.KindOpenAI, url: "https://api.moonshot.cn/v1"},
	{label: "Qwen", icon: icons.AiQwen, kind: store.KindOpenAI, url: "https://dashscope.aliyuncs.com/compatible-mode/v1"},
	{label: "Zhipu", icon: icons.AiZai, kind: store.KindOpenAI, url: "https://api.z.ai/api/paas/v4", urlZH: "https://open.bigmodel.cn/api/paas/v4"},
	{label: "MiniMax", icon: icons.AiMinimax, kind: store.KindOpenAI, url: "https://api.minimax.io/v1", urlZH: "https://api.minimaxi.com/v1"},
	{label: "OpenCode", icon: icons.AiOpencode, kind: store.KindOpenAI, url: "https://opencode.ai/inference/openai/v1", modelsURL: "https://opencode.ai/inference/v1"},
	{label: "OpenCode Go", icon: icons.AiOpencode, kind: store.KindOpenAI, url: "https://opencode.ai/inference/go/openai/v1", modelsURL: "https://opencode.ai/inference/go/v1"},
	{label: "Ollama", icon: icons.AiOllama, kind: store.KindOpenAI, url: "http://localhost:11434/v1"},
	{label: "Claude Code CLI", icon: icons.AiClaude, kind: store.KindClaudeCLI},
	{label: "Codex CLI", icon: icons.AiOpenai, kind: store.KindCodexCLI},
	{label: "OpenCode CLI", icon: icons.AiOpencode, kind: store.KindOpenCodeCLI},
	{label: "Pi CLI", icon: icons.Bot, kind: store.KindPiCLI},
	{label: "Qoder CLI", icon: icons.AiQoder, kind: store.KindQoderCLI},
	{label: "Cursor CLI", icon: icons.AiCursor, kind: store.KindCursorCLI},
	{label: "CodeBuddy CLI", icon: icons.AiCodebuddy, kind: store.KindCodeBuddyCLI},
	{label: "Antigravity CLI", icon: icons.AiAntigravity, kind: store.KindAntigravityCLI},
	{label: "Kiro CLI", icon: icons.Bot, kind: store.KindKiroCLI},
	{label: "OMP CLI", icon: icons.Bot, kind: store.KindOmpCLI},
	{label: "ACP Agent", icon: icons.AiAcp, kind: store.KindACP},
	{label: "无限星河AI（Infistar）", icon: icons.AiInfistar, kind: store.KindOpenAI, url: "https://infistar.cc/v1",
		badge: "低至 0.1 折", badgeEN: "Up to 99% off", badgeTW: "低至 0.1 折",
		apiKeyURL: "https://www.infistar.cc/register?aff=K5XPAUYA&ref_source=link"},
	{icon: icons.Plug, kind: store.KindOpenAI}, // custom
}

const aiPresetCustom = len(aiPresets) - 1

// Group headers have hit IDs outside the range of selectable presets.
const (
	aiPresetAPIHeader = len(aiPresets) + iota
	aiPresetCLIHeader
)

var aiPresetShortcuts, aiPresetGroups, aiSponsorPresets = aiPresetColumns()

// aiPresetColumns keeps direct choices and sponsors separate from collapsible providers.
func aiPresetColumns() (shortcuts []int, groups [2][]int, sponsors []int) {
	shortcuts = []int{aiPresetCustom}
	for index, preset := range aiPresets[:aiPresetCustom] {
		switch {
		case preset.badge != "":
			sponsors = append(sponsors, index)
		case preset.kind == store.KindACP:
			shortcuts = append(shortcuts, index)
		case store.IsCLIKind(preset.kind):
			groups[1] = append(groups[1], index)
		default:
			groups[0] = append(groups[0], index)
		}
	}
	return
}

// aiPresetRows maps visible rows to stable preset or group IDs.
func aiPresetRows(expanded [2]bool) []int {
	rows := make([]int, 0, len(aiPresets)+2)
	rows = append(rows, aiPresetShortcuts...)
	for i, group := range aiPresetGroups {
		rows = append(rows, aiPresetAPIHeader+i)
		if expanded[i] {
			rows = append(rows, group...)
		}
	}
	return rows
}

func (preset aiPreset) address(language i18n.Language) string {
	if language == i18n.Chinese && preset.urlZH != "" {
		return preset.urlZH
	}
	return preset.url
}

// badgeText is what a sponsor offers, in the interface language. A provider that
// is not a sponsor has none.
func (preset aiPreset) badgeText(language i18n.Language) string {
	switch language {
	case i18n.Chinese:
		return preset.badge
	case i18n.TraditionalChinese:
		return preset.badgeTW
	}
	return preset.badgeEN
}

// aiPresetLabel is what the preset is called in the list.
func (state *State) aiPresetLabel(index int) string {
	switch index {
	case aiPresetAPIHeader:
		return "API"
	case aiPresetCLIHeader:
		return "CLI"
	case aiPresetCustom:
		return state.messages.AISettings.FormPresetCustom
	}
	return aiPresets[index].labelIn(state.language)
}

// labelIn is the preset's name in the interface language: its own, or the name
// it is given for that language.
func (preset aiPreset) labelIn(language i18n.Language) string {
	switch language {
	case i18n.English:
		if preset.labelEN != "" {
			return preset.labelEN
		}
	case i18n.TraditionalChinese:
		if preset.labelTW != "" {
			return preset.labelTW
		}
	}
	return preset.label
}

// aiSponsorPreset is the sponsor whose address the form is filled with, if any:
// its key row then offers where the sponsor's readers get a key.
func (state *State) aiSponsorPreset() (aiPreset, bool) {
	cfg := &state.ai.cfg
	index := aiPresetOf(store.Provider{Kind: cfg.kind, BaseURL: cfg.baseURL.String()})
	if index == aiPresetCustom || aiPresets[index].apiKeyURL == "" {
		return aiPreset{}, false
	}
	return aiPresets[index], true
}

// aiChoosePreset toggles a group in place or applies a provider and closes the picker.
func (state *State) aiChoosePreset(index int) {
	cfg := &state.ai.cfg
	if index == aiPresetAPIHeader || index == aiPresetCLIHeader {
		group := index - aiPresetAPIHeader
		cfg.presetExpanded[group] = !cfg.presetExpanded[group]
		row := slices.Index(aiPresetRows(cfg.presetExpanded), index)
		cfg.presetLists[0].Select(row)
		if cfg.presetExpanded[group] {
			cfg.presetLists[0].ScrollIntoView(row + 1)
		} else {
			cfg.presetLists[0].ScrollIntoView(row)
		}
		return
	}
	state.aiChoosePresetFrom(cfg.preset, index)
	cfg.presetOpen = false
}

// aiChoosePresetFrom fills the form from a preset, from being the preset the
// form was showing before. The name follows the preset only while it is still
// what a preset put there, so a name typed by hand stays.
func (state *State) aiChoosePresetFrom(from, index int) {
	cfg := &state.ai.cfg
	if index < 0 || index >= len(aiPresets) {
		return
	}
	preset := aiPresets[index]
	if name := cfg.name.String(); name == "" || from >= 0 && name == state.aiPresetName(from) {
		cfg.name.SetSelection(text.Range{Start: 0, End: cfg.name.RuneCount()})
		cfg.name.Insert(state.aiPresetName(index))
	}
	cfg.baseURL.SetSelection(text.Range{Start: 0, End: cfg.baseURL.RuneCount()})
	cfg.baseURL.Insert(preset.address(state.language))
	cfg.modelsURL.SetSelection(text.Range{Start: 0, End: cfg.modelsURL.RuneCount()})
	cfg.modelsURL.Insert(preset.modelsURL)
	// The preset decides the protocol and header style; a choice left over
	// from a previous preset or custom provider would point the new address
	// at the wrong API.
	cfg.authStyle, cfg.apiFormat = "", ""
	if store.IsCLIKind(preset.kind) {
		if from != index {
			// A path belongs to one CLI executable, not to the preset slot.
			cfg.cliPath = text.Editor{}
			cfg.cliPath.Restrict(printableLine, 4096)
			cfg.cliAutoPath, cfg.cliPathMissing = "", false
		}
		cfg.apiKey = text.Editor{}
		cfg.hadKey = false
	}
	cfg.kind, cfg.preset = preset.kind, index
	state.aiDiscoverCLIPath()
}

// aiPresetName leaves custom and ACP provider names for the user to enter.
func (state *State) aiPresetName(index int) string {
	if index == aiPresetCustom || aiPresets[index].kind == store.KindACP {
		return ""
	}
	return aiPresets[index].label
}

// aiPresetOf is the preset a saved provider points at, or aiPresetCustom. Only the
// provider's name, kind and address are stored, not which preset it began as, and
// the name is the user's to change, so the address decides: a preset's host, in
// either of its regions. When several presets share one host, as OpenCode's
// pay-as-you-go and Go endpoints do, the address's path decides between them.
// No address is the official one of the provider's kind.
func aiPresetOf(provider store.Provider) int {
	if store.IsCLIKind(provider.Kind) {
		for index, preset := range aiPresets {
			if preset.kind == provider.Kind {
				return index
			}
		}
		return aiPresetCustom
	}
	if strings.TrimSpace(provider.BaseURL) == "" {
		if provider.Kind == store.KindAnthropic {
			return 0
		}
		return 1
	}
	host := aiHost(provider.BaseURL)
	if host == "" {
		return aiPresetCustom
	}
	matches := make([]int, 0, 1)
	for index, preset := range aiPresets {
		if index == aiPresetCustom {
			break
		}
		if host == aiHost(preset.url) || preset.urlZH != "" && host == aiHost(preset.urlZH) {
			matches = append(matches, index)
		}
	}
	if len(matches) == 1 {
		return matches[0]
	}
	path := aiAddressPath(provider.BaseURL)
	for _, index := range matches {
		preset := aiPresets[index]
		if path == aiAddressPath(preset.url) || preset.urlZH != "" && path == aiAddressPath(preset.urlZH) {
			return index
		}
	}
	return aiPresetCustom
}

// aiHost is the lower-case host of an address, with its port, and with the
// loopback address written as localhost; empty when there is none.
func aiHost(address string) string {
	address = strings.TrimSpace(address)
	if address == "" {
		return ""
	}
	if !strings.Contains(address, "://") {
		address = "https://" + address
	}
	parsed, err := url.Parse(address)
	if err != nil {
		return ""
	}
	host := strings.ToLower(parsed.Host)
	return strings.Replace(host, "127.0.0.1", "localhost", 1)
}

// aiAddressPath is the lower-case path of an address, without trailing slashes
// and without a pasted API route suffix, so two addresses for the same base
// compare equal; empty when there is none.
func aiAddressPath(address string) string {
	address = strings.TrimSpace(address)
	if address == "" {
		return ""
	}
	if !strings.Contains(address, "://") {
		address = "https://" + address
	}
	parsed, err := url.Parse(address)
	if err != nil {
		return ""
	}
	path := strings.ToLower(strings.TrimRight(parsed.Path, "/"))
	for _, suffix := range []string{"/chat/completions", "/responses", "/messages", "/models"} {
		if strings.HasSuffix(path, suffix) {
			path = strings.TrimRight(path[:len(path)-len(suffix)], "/")
			break
		}
	}
	return path
}

// aiProviderIcon is the mark shown for a saved provider: its preset's, or the
// gear of the custom entry.
func aiProviderIcon(provider store.Provider) gfx.Icon {
	return aiPresets[aiPresetOf(provider)].icon
}
