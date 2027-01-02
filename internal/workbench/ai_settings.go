package workbench

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"motty/internal/ai/agent"
	"motty/internal/ai/cli"
	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/mcp"
	"motty/internal/ai/probe"
	"motty/internal/ai/reasoning"
	"motty/internal/ai/store"
	"motty/internal/aiproviderimport"
	"motty/internal/vault"

	"golang.org/x/net/http/httpguts"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

// The assistant's settings section is a part of the Settings page. Its state
// lives in aiState.cfg; everything it persists goes to the AI database, one
// write per choice, and is read back by reloadAI so the page and the engine
// always see the stored values.

// Hit identities of the assistant's settings section are names in a place of
// their own; its lists are scopes whose rows are numbered items.
//
// aiSettingsHits is the place of the controls this file paints.
var aiSettingsHits = tree.Feature("ai-settings")

var (
	hitAISetProviderAdd        = tree.ID(aiSettingsHits, "ai-set-provider-add")
	hitAISetProviderImport     = tree.ID(aiSettingsHits, "ai-set-provider-import")
	hitAISetImportSource       = tree.Sub(aiSettingsHits, tree.Name("ai-set-import-source")) // preview, per source
	hitAISetImportChoose       = tree.ID(aiSettingsHits, "ai-set-import-choose")
	hitAISetImportBack         = tree.ID(aiSettingsHits, "ai-set-import-back")
	hitAISetImportApply        = tree.ID(aiSettingsHits, "ai-set-import-apply")
	hitAISetImportClose        = tree.ID(aiSettingsHits, "ai-set-import-close")
	hitAISetImportList         = tree.ID(aiSettingsHits, "ai-set-import-list")            // scroll state and group hit
	hitAISetImportRow          = tree.Sub(aiSettingsHits, tree.Name("ai-set-import-row")) // select, per candidate
	hitAISetFormDismiss        = tree.ID(aiSettingsHits, "ai-set-form-dismiss")
	hitAISetFormClose          = tree.ID(aiSettingsHits, "ai-set-form-close")
	hitAISetFormCancel         = tree.ID(aiSettingsHits, "ai-set-form-cancel")
	hitAISetFormSubmit         = tree.ID(aiSettingsHits, "ai-set-form-submit")
	hitAISetFormName           = tree.ID(aiSettingsHits, "ai-set-form-name")
	hitAISetFormPreset         = tree.ID(aiSettingsHits, "ai-set-form-preset")            // the field that opens the picker
	hitAISetPresetRow          = tree.Sub(aiSettingsHits, tree.Name("ai-set-preset-row")) // choose, per preset
	hitAISetPresetDismiss      = tree.ID(aiSettingsHits, "ai-set-preset-dismiss")
	hitAISetFormURL            = tree.ID(aiSettingsHits, "ai-set-form-url")
	hitAISetFormModelsURL      = tree.ID(aiSettingsHits, "ai-set-form-models-url")
	hitAISetFormProxy          = tree.ID(aiSettingsHits, "ai-set-form-proxy")
	hitAISetFormHeader         = tree.Sub(aiSettingsHits, tree.Name("ai-set-form-header"))
	hitAISetFormHeaderValue    = tree.Sub(aiSettingsHits, tree.Name("ai-set-form-header-value"))
	hitAISetFormHeaderRemove   = tree.Sub(aiSettingsHits, tree.Name("ai-set-form-header-remove"))
	hitAISetFormHeaderAdd      = tree.ID(aiSettingsHits, "ai-set-form-header-add")
	hitAISetFormHeaderHelp     = tree.ID(aiSettingsHits, "ai-set-form-header-help")
	hitAISetFormKey            = tree.ID(aiSettingsHits, "ai-set-form-key")
	hitAISetFormGetKey         = tree.ID(aiSettingsHits, "ai-set-form-get-key")
	hitAISetFormProxyHelp      = tree.ID(aiSettingsHits, "ai-set-form-proxy-help")
	hitAISetFormFormatHelp     = tree.ID(aiSettingsHits, "ai-set-form-format-help")
	hitAISetFormAutoModelsHelp = tree.ID(aiSettingsHits, "ai-set-form-auto-models-help")
	hitAISetFormCLIPath        = tree.ID(aiSettingsHits, "ai-set-form-cli-path")
	hitAISetConfirmCancel      = tree.ID(aiSettingsHits, "ai-set-confirm-cancel")
	hitAISetConfirmAction      = tree.ID(aiSettingsHits, "ai-set-confirm-action")
	hitAISetFetchModels        = tree.ID(aiSettingsHits, "ai-set-fetch-models")
	hitAISetModelSearch        = tree.ID(aiSettingsHits, "ai-set-model-search")
	hitAISetModelInput         = tree.ID(aiSettingsHits, "ai-set-model-input")
	hitAISetModelAdd           = tree.ID(aiSettingsHits, "ai-set-model-add")
	hitAISetModelsExpand       = tree.ID(aiSettingsHits, "ai-set-models-expand")
	hitAISetStepsMinus         = tree.ID(aiSettingsHits, "ai-set-steps-minus")
	hitAISetStepsValue         = tree.ID(aiSettingsHits, "ai-set-steps-value")
	hitAISetStepsPlus          = tree.ID(aiSettingsHits, "ai-set-steps-plus")
	hitAISetRedact             = tree.ID(aiSettingsHits, "ai-set-redact")
	hitAIInstructions          = tree.ID(aiSettingsHits, "ai-instructions")
	hitAISaveInstructions      = tree.ID(aiSettingsHits, "ai-save-instructions")
	hitAISetHistory            = tree.ID(aiSettingsHits, "ai-set-history")
	hitAISetClearHistory       = tree.ID(aiSettingsHits, "ai-set-clear-history")
	hitAIMCPBlocklist          = tree.ID(aiSettingsHits, "ai-mcp-blocklist")
	hitAISaveMCPBlocklist      = tree.ID(aiSettingsHits, "ai-save-mcp-blocklist")
	hitAISetMCPEnabled         = tree.ID(aiSettingsHits, "ai-set-mcp-enabled")
	hitAISetMCPPort            = tree.ID(aiSettingsHits, "ai-set-mcp-port")
	hitAISetMCPListenHost      = tree.ID(aiSettingsHits, "ai-set-mcp-listen-host")
	hitAISetMCPCopyEntry       = tree.ID(aiSettingsHits, "ai-set-mcp-copy-entry")
	hitAISetMCPCopy            = tree.ID(aiSettingsHits, "ai-set-mcp-copy")
	hitAISetMCPCopyURL         = tree.ID(aiSettingsHits, "ai-set-mcp-copy-url")
	hitAISetMCPCopyToken       = tree.ID(aiSettingsHits, "ai-set-mcp-copy-token")
	hitAISetMCPReset           = tree.ID(aiSettingsHits, "ai-set-mcp-reset")
	hitAISetMCPQuiet           = tree.ID(aiSettingsHits, "ai-set-mcp-approval-notify")
)

// Rows of the provider and model lists have a block of identities each.
const (
	aiMaxProviderRows  = 100
	aiModelPreviewSize = 8
)

var (
	hitAISetProviderRow    = tree.Sub(aiSettingsHits, tree.Name("ai-set-provider-row"))    // select, per provider
	hitAISetProviderSwitch = tree.Sub(aiSettingsHits, tree.Name("ai-set-provider-switch")) // enable, per provider
	hitAISetProviderEdit   = tree.Sub(aiSettingsHits, tree.Name("ai-set-provider-edit"))
	hitAISetProviderUse    = tree.Sub(aiSettingsHits, tree.Name("ai-set-provider-use"))
	hitAISetProviderDelete = tree.Sub(aiSettingsHits, tree.Name("ai-set-provider-delete"))
	hitAISetModelDelete    = tree.Sub(aiSettingsHits, tree.Name("ai-set-model-delete"))
	hitAISetModelUse       = tree.Sub(aiSettingsHits, tree.Name("ai-set-model-use"))
	hitAISetModelSwitch    = tree.Sub(aiSettingsHits, tree.Name("ai-set-model-switch"))
	hitAISetModelProbeAll  = tree.ID(aiSettingsHits, "ai-set-model-probe-all")
	hitAISetModelsClear    = tree.ID(aiSettingsHits, "ai-set-models-clear")
	hitAISetProbeStart     = tree.ID(aiSettingsHits, "ai-set-probe-start")
	hitAISetModelProbe     = tree.Sub(aiSettingsHits, tree.Name("ai-set-model-probe"))

	hitAISetModelReasoning  = tree.Sub(aiSettingsHits, tree.Name("ai-set-model-reasoning"))
	hitAISetReasoningSave   = tree.ID(aiSettingsHits, "ai-set-reasoning-save")
	hitAISetReasoningCancel = tree.ID(aiSettingsHits, "ai-set-reasoning-cancel")
	hitAISetReasoningClose  = tree.ID(aiSettingsHits, "ai-set-reasoning-close")
)

// aiDialogKind is which of the section's dialogs is up.
type aiDialogKind uint8

const (
	aiDialogNone aiDialogKind = iota
	aiDialogProvider
	aiDialogDelete
	aiDialogClear
	aiDialogCLILogin
	aiDialogCLIConfirm
	aiDialogImport
	aiDialogMCPAllowAll
	aiDialogAgentAllowAll
	aiDialogProbe
	aiDialogModelReasoning
	aiDialogRouteRule
	aiDialogClearModels
)

// aiModelFilter specifies the filtering condition for models of a provider.
type aiModelFilter uint8

const (
	aiModelFilterAll aiModelFilter = iota
	aiModelFilterEnabled
	aiModelFilterInUse
)

// aiModelSort specifies the sort order for models of a provider.
type aiModelSort uint8

const (
	aiModelSortDefault aiModelSort = iota
	aiModelSortLatencyAsc
	aiModelSortLatencyDesc
	aiModelSortNameAsc
)

// aiCopyState is what the "copy client configuration" button last did.
type aiCopyState uint8

const (
	aiCopyIdle aiCopyState = iota
	aiCopyDone
	aiCopyFailed
)

// aiFetch is a model list being fetched from a provider. revision is the
// stored catalog revision the request started from; the result may only be
// written while it holds.
type aiFetch struct {
	providerID string
	cancel     context.CancelFunc
	revision   int64
}

// aiSettingsUI is the transient state of the settings section: the open
// aiFormFocus says which field of the provider form the application asks the
// focus for; zero means none. The form binds its fields to it, so an invalid
// field can take the focus after a rejected submit.
type aiFormFocus uint8

const (
	aiFormFocusNone aiFormFocus = iota
	aiFormFocusName
	aiFormFocusCLIPath
	aiFormFocusURL
	aiFormFocusModelsURL
	aiFormFocusProxy
	aiFormFocusHeaderValue
	aiFormFocusKey
)

// aiHeaderRow is one editable header pair of the provider form. Rows live
// as pointers, so a row's editors keep their addresses while rows are added
// above or removed before them, and the bound fields never go stale.
type aiHeaderRow struct {
	name       text.Editor
	value      text.Editor
	nameField  ui.Field
	valueField ui.Field
}

// aiFormFocusHeaderNames and aiFormFocusHeaderValues give the header rows'
// editors focus values of their own: values bound to one field must be
// unique, and the rows count grows while the form is open. The named values
// above stay below these, so validation can focus the indexed field.
func aiFormFocusHeaderNames(i int) aiFormFocus {
	return aiFormFocus(100 + 2*i)
}

func aiFormFocusHeaderValues(i int) aiFormFocus {
	return aiFormFocus(101 + 2*i)
}

// dialog, the selected provider and the outcome of the last action. The saved
// choices themselves are in aiState.settings.
type aiSettingsUI struct {
	dialog aiDialogKind

	// The provider dialog. editID is empty when a provider is being added.
	editID string
	kind   string
	// preset is the entry of aiPresets the form was last filled from.
	preset int
	// The exact name inserted before another window may change the language.
	presetName string
	// presetOpen shows the provider picker under the form's preset field, and
	// presetFocus asks for the keyboard in its list as it opens. The two lists
	// keep their rows, pointers and scroll between paints.
	presetOpen     bool
	presetFocus    bool
	presetLists    [2]ui.ListState
	name           text.Editor
	baseURL        text.Editor
	modelsURL      text.Editor
	proxyURL       text.Editor
	headers        []*aiHeaderRow
	savedHeaders   []store.ProviderHeader
	headersUnread  bool // the vault could not supply the existing values
	apiKey         text.Editor
	cliPath        text.Editor
	cliAutoPath    string
	cliPathMissing bool
	authStyle      string // Anthropic only; empty means the API key default
	apiFormat      string // OpenAI-compatible only; empty means Chat Completions
	hadKey         bool
	// keySaved says apiKey holds the key read from the vault when the form
	// opened; emptying such a field removes the saved key. savedKey is that
	// key, so an unchanged field writes nothing back.
	keySaved         bool
	savedKey         string
	formErr          string
	formErrSelection ui.TextSelectionState // what the user selected of formErr, to copy it
	formFocus        aiFormFocus
	// deleteID is the provider the delete question is about.
	deleteID string
	// A pending sign-in belongs to this provider page. A new dialog,
	// provider selection or navigation cancels the action, not the probe.
	loginCheck  *aiCLIAuthCheck
	loginID     string
	loginDevice bool

	selected       string // provider whose models are listed
	modelsExpanded bool   // show all filtered models
	// modelsStacked says the last paint put the models' filter and sort on
	// rows of their own, the page being too narrow for both on one.
	modelsStacked      bool
	modelFilter        aiModelFilter
	modelSort          aiModelSort
	modelSearch        text.Editor
	modelSearchLast    string
	instructions       string
	mcpBlocklist       string
	mcpRuleError       string
	mcpRuleErrorDraft  string
	modelInput         text.Editor
	stepsInput         text.Editor
	mcpPortInput       text.Editor
	mcpListenHostInput text.Editor
	agentCmdInput      text.Editor
	// Field handles are bound once before the page declares them.
	modelSearchField, modelField, stepsField, mcpPortField, mcpListenHostField, agentCmdField ui.Field
	// stepsEditing says the step field is being typed into; the stored setting
	// changes when the edit is committed.
	stepsEditing         bool
	mcpPortEditing       bool
	mcpListenHostEditing bool
	agentCmdEditing      bool
	defaultModelChoice   string
	defaultModelKeys     []string
	defaultModelOptions  []aiDefaultModelChoice
	targetLimitEdit      numberStepperEdit

	probeResults    map[string]map[string]probe.Result
	probeCancel     context.CancelFunc
	probingProvider string
	probingModel    string
	// probeSeq is the run a result belongs to: a probe started later makes the
	// results of the one it replaced arrive stale and get dropped.
	probeSeq         uint64
	probeProgress    [2]int
	probeConcurrency int
	probeTimeout     time.Duration

	fetch              *aiFetch
	fetched            bool // a fetch ended: with fetchCount models, or fetchErr
	fetchCount         int
	fetchErr           string
	fetchUnsupported   bool
	modelErr           string
	probeErrModel      string
	notice             string // why the last change could not be stored
	clearedDone        bool
	copied             aiCopyState
	copyTarget         gfx.ID
	mcpClient          aiMCPClient
	mcpVia             mcpVia // which client configuration the MCP page shows
	mcpPortError       bool   // the port last typed was refused
	mcpListenHostError bool   // the listen address last typed was refused
	mcpPreviewLines    []string
	agentClient        aiMCPClient
	agentPreviewLines  []string
	agentProgram       string
	agentDataDir       string
	agentPreviewClient aiMCPClient
	agentPreviewCmd    string
	agentPreviewConfig string
	agentHostsView     agentHostsViewUI
	tokenReset         bool
	loadPosted         bool // the first load was queued from a paint

	// The provider import dialog. The candidates carry credentials until the
	// dialog closes or the import ends; only key presence is ever painted.
	importStep         aiImportStep
	importSources      []aiproviderimport.SourceInfo
	importCandidates   []aiproviderimport.Candidate
	importSelected     map[int]bool
	importErr          string
	importErrSelection ui.TextSelectionState // what the user selected of importErr, to copy it
	importResult       aiImportResult

	// The reasoning configuration dialog for a model.
	reasoningModelName   string
	reasoningProviderID  string
	reasoningMode        int    // 0: Auto, 1: Enabled, 2: Disabled
	reasoningPreset      int    // 0: 3档(low,medium,high), 1: 6档(minimal..max), 2: 2档(default,high)
	reasoningDefault     string // default level chosen in the dialog
	reasoningAutoDefault string // saved auto-mode override of the edited model

	// The form's fields share the editors the application reads. They are bound
	// once, by the page that declares them.
	formBound     bool
	formName      ui.Field
	formCLIPath   ui.Field
	formBaseURL   ui.Field
	formModelsURL ui.Field
	formProxyURL  ui.Field
	formAPIKey    ui.Field

	// proxyHadPassword says a proxy password is in the vault; leaving the proxy
	// address unchanged keeps it.
	proxyHadPassword bool
	// inputBound says the model-name and step-count fields are bound.
	inputBound bool
	// formKeyShown shows the API key instead of its bullets.
	formKeyShown bool
	// formKind, formAuth, formFormat and formAutoModels are the forms'
	// choices' bound values.
	formKind, formAuth, formFormat, formAutoModels string
	// excluded is the selected provider's exclusion tombstone set, valid
	// while excludedFor names that provider.
	excluded    map[string]bool
	excludedFor string
}

func (state *State) aiSettingsVisible() bool {
	return state.activeSection == sectionSettings && state.modal == modalNone
}

// Only the assistant and MCP pages need these choices. On the web, opening
// the store makes a synchronous relay request for each SQL statement.
func (state *State) aiSettingsOpened() {
	state.ai.cfg.mcpPortError = false
	state.ai.cfg.mcpListenHostError = false
	if state.settingsCategory != settingsAssistant && state.settingsCategory != settingsMCP {
		return
	}
	_, _ = state.aiStore()
	if browserPlatform() && state.settingsCategory == settingsMCP {
		state.reloadAISettings()
		if db := state.ai.store; db != nil {
			state.ai.agentAudit, _ = db.Audit(agentAuditShown)
			state.ai.agentSummary.lines = nil
		}
		return
	}
	if state.ai.cfg.agentProgram == "" {
		state.ai.cfg.agentProgram = state.agentExecutable()
		state.ai.cfg.agentDataDir = filepath.Dir(state.options.KnownHostsPath)
		state.ai.cfg.agentPreviewConfig = ""
	}
	if state.settingsCategory == settingsAssistant {
		state.aiRefreshExclusions()
		state.aiAutoFetchModels()
	}
}

// aiExclusions returns the selected provider's exclusion tombstones: model
// names the user removed, which the fetch merge skips. The set reloads when
// the inspected provider changes, follows deletions and clear-all, and reads
// from the store once per provider.
func (state *State) aiExclusions() map[string]bool {
	cfg := &state.ai.cfg
	provider, ok := state.aiSelectedProvider()
	if !ok {
		return nil
	}
	if cfg.excludedFor != provider.ID || cfg.excluded == nil {
		db, err := state.aiStore()
		var set map[string]bool
		if err == nil {
			set, err = db.ModelExclusions(provider.ID)
		}
		if err != nil {
			set = map[string]bool{}
		}
		cfg.excluded, cfg.excludedFor = set, provider.ID
	}
	return cfg.excluded
}

// aiRefreshExclusions reloads the exclusion tombstones for the selected
// provider, so a change another window made is seen on the next entry.
func (state *State) aiRefreshExclusions() {
	cfg := &state.ai.cfg
	cfg.excluded, cfg.excludedFor = nil, ""
	state.aiExclusions()
}

// aiAutoRefreshAttempted tracks one automatic attempt per provider and database
// across settings windows for this process.
var aiAutoRefreshAttempted sync.Map

// aiAutoRefreshKey identifies the provider in this database across settings windows.
func (state *State) aiAutoRefreshKey(providerID string) [2]string {
	path := state.options.AIStorePath
	if path == "" {
		path = filepath.Join(filepath.Dir(state.options.StatePath), "ai.db")
	}
	return [2]string{path, providerID}
}

// aiAutoFetchModels tries discovery once for an enabled provider with a missing
// or invalidated catalog and only uses credentials that are already available.
func (state *State) aiAutoFetchModels() {
	provider, ok := state.aiSelectedProvider()
	if !ok || !provider.Enabled || !provider.AutoModels || state.ai.storeErr != nil ||
		state.ai.cfg.fetch != nil || !provider.ModelsRefreshedAt.IsZero() {
		return
	}
	isCLI := store.IsCLIKind(provider.Kind)
	excluded := state.aiExclusions()
	shown := false
	for _, model := range state.ai.models {
		if model.ProviderID != provider.ID || excluded[model.Name] {
			continue
		}
		if !provider.ModelsInvalidated && (!isCLI || model.Name != "default") {
			return // the list already holds a model the user can see
		}
		shown = true
	}
	// A catalog the user excluded down to nothing stays empty: fetching
	// again would only bring back the names the user removed.
	if len(excluded) > 0 && !shown && !provider.ModelsInvalidated {
		return
	}
	provider, ready := state.aiKeyedProvider(provider, nil)
	if !ready || (!isCLI && provider.APIKey == "") {
		return
	}
	if _, attempted := aiAutoRefreshAttempted.LoadOrStore(state.aiAutoRefreshKey(provider.ID), struct{}{}); attempted {
		return
	}
	state.ai.cfg.selected = provider.ID
	if !state.aiStartModelFetch(provider) {
		// An attempt that did not leave does not use up the one automatic
		// try: once discovery is on again the provider still gets it.
		aiAutoRefreshAttempted.Delete(state.aiAutoRefreshKey(provider.ID))
	}
}

// The step-count field accepts this range. The agent treats a zero MaxSteps as
// unlimited, but the settings page never produces that value.
const (
	aiStepsMin = 1
	aiStepsMax = 500
)

func aiClampSteps(steps int) int {
	return min(max(steps, aiStepsMin), aiStepsMax)
}

// decimalDigit accepts the digits used by numeric settings fields.
func decimalDigit(r rune) bool { return r >= '0' && r <= '9' }

// newStepsInput is the step count's editor, holding value, with the digits and
// length the field accepts. An editor is restricted when it is made: clearing one
// with the zero editor would drop the restriction for the rest of the config's
// life.
func newStepsInput(value string) text.Editor {
	var editor text.Editor
	editor.Restrict(decimalDigit, 3)
	editor.Insert(value)
	return editor
}

func newMCPPortInput(value string) text.Editor {
	var editor text.Editor
	editor.Restrict(decimalDigit, 5)
	editor.Insert(value)
	return editor
}

func newMCPListenHostInput(value string) text.Editor {
	var editor text.Editor
	editor.Restrict(printableLine, 64)
	editor.Insert(value)
	return editor
}

func newAgentCommandInput(value string) text.Editor {
	var editor text.Editor
	editor.Restrict(printableLine, 4096)
	editor.Insert(value)
	return editor
}

// newModelInput is an empty model name's editor with the characters and length the
// field accepts.
func newModelInput() text.Editor {
	var model text.Editor
	model.Restrict(modelNameRune, 200)
	return model
}

// newModelSearch returns an empty model search editor with single-line and length limits.
func newModelSearch() text.Editor {
	var search text.Editor
	search.Restrict(printableLine, 200)
	return search
}

// aiModelSearchQuery returns the normalized search query for the model list.
func (state *State) aiModelSearchQuery() string {
	return strings.ToLower(strings.TrimSpace(state.ai.cfg.modelSearch.String()))
}

// aiModelMatchesSearch reports whether a model's name or localized label matches
// every whitespace-separated token in query (case-insensitively).
func aiModelMatchesSearch(name, displayLabel, query string) bool {
	if query == "" {
		return true
	}
	lowerName := strings.ToLower(name)
	lowerLabel := ""
	if displayLabel != "" && displayLabel != name {
		lowerLabel = strings.ToLower(displayLabel)
	}
	for _, token := range strings.Fields(query) {
		if !strings.Contains(lowerName, token) && (lowerLabel == "" || !strings.Contains(lowerLabel, token)) {
			return false
		}
	}
	return true
}

// aiSetSteps stores a step count, clamped to the range the field accepts.
func (state *State) aiSetSteps(steps int) {
	steps = aiClampSteps(steps)
	if steps == state.ai.settings.maxSteps {
		return
	}
	state.aiPut("ai.max_steps", strconv.Itoa(steps))
}

// aiStepBy moves the step count by delta, committing a field edit first.
func (state *State) aiStepBy(delta int) {
	state.aiCommitSteps()
	state.aiSetSteps(state.ai.settings.maxSteps + delta)
}

// aiBeginStepsEdit opens the field for typing, seeded with the stored value.
func (state *State) aiBeginStepsEdit() {
	cfg := &state.ai.cfg
	if cfg.stepsEditing {
		return
	}
	cfg.stepsInput = newStepsInput(strconv.Itoa(state.ai.settings.maxSteps))
	cfg.stepsInput.SetSelection(text.Range{Start: 0, End: cfg.stepsInput.RuneCount()})
	cfg.stepsEditing = true
}

// aiCommitSteps stores what was typed in the field, if it is a number, and
// closes the edit. An empty or malformed value leaves the setting unchanged.
func (state *State) aiCommitSteps() {
	cfg := &state.ai.cfg
	if !cfg.stepsEditing {
		return
	}
	cfg.stepsEditing = false
	value := strings.TrimSpace(cfg.stepsInput.String())
	cfg.stepsInput = newStepsInput("")
	steps, err := strconv.Atoi(value)
	if err != nil {
		return
	}
	state.aiSetSteps(steps)
}

func (state *State) aiBeginMCPPortEdit() {
	cfg := &state.ai.cfg
	if cfg.mcpPortEditing {
		return
	}
	value := ""
	if port := state.ai.settings.mcpPort; port != 0 {
		value = strconv.Itoa(port)
	}
	cfg.mcpPortInput = newMCPPortInput(value)
	cfg.mcpPortInput.SetSelection(text.Range{Start: 0, End: cfg.mcpPortInput.RuneCount()})
	cfg.mcpPortEditing, cfg.mcpPortError = true, false
}

func (state *State) aiCommitMCPPort() {
	cfg := &state.ai.cfg
	if !cfg.mcpPortEditing {
		return
	}
	cfg.mcpPortEditing = false
	value := strings.TrimSpace(cfg.mcpPortInput.String())
	cfg.mcpPortInput = newMCPPortInput("")
	port, err := parseMCPFixedPort(value)
	if err != nil {
		// Said beside the port, where it was typed, not at the page's top.
		cfg.mcpPortError = true
		return
	}
	cfg.mcpPortError = false
	if port == state.ai.settings.mcpPort && state.ai.mcpError == "" {
		return
	}
	value = ""
	if port != 0 {
		value = strconv.Itoa(port)
	}
	state.aiPut("ai.mcp.fixed_port", value)
}

func (state *State) aiBeginMCPListenHostEdit() {
	cfg := &state.ai.cfg
	if cfg.mcpListenHostEditing {
		return
	}
	cfg.mcpListenHostInput = newMCPListenHostInput(state.ai.settings.mcpListenHost)
	cfg.mcpListenHostInput.SetSelection(text.Range{Start: 0, End: cfg.mcpListenHostInput.RuneCount()})
	cfg.mcpListenHostEditing, cfg.mcpListenHostError = true, false
}

func (state *State) aiCommitMCPListenHost() {
	cfg := &state.ai.cfg
	if !cfg.mcpListenHostEditing {
		return
	}
	cfg.mcpListenHostEditing = false
	value := strings.TrimSpace(cfg.mcpListenHostInput.String())
	cfg.mcpListenHostInput = newMCPListenHostInput("")
	host, err := parseMCPListenHost(value)
	if err != nil {
		cfg.mcpListenHostError = true
		return
	}
	cfg.mcpListenHostError = false
	if host == state.ai.settings.mcpListenHost && state.ai.mcpError == "" {
		return
	}
	state.aiPut("ai.mcp.listen_host", host)
}

func (state *State) aiSettingsClick(id gfx.ID) bool {
	if !state.aiSettingsVisible() {
		return false
	}
	cfg := &state.ai.cfg
	if tree.Within(id.Scope(), aiSettingsHits) {
		cfg.clearedDone, cfg.copied, cfg.tokenReset, cfg.notice = false, aiCopyIdle, false, ""
		// A refused port or listen address is said until the next press; a
		// press that commits another refused one says it again just below.
		cfg.mcpPortError = false
		cfg.mcpListenHostError = false
	}
	if cfg.dialog == aiDialogNone && cfg.mcpPortEditing && id != hitAISetMCPPort {
		state.aiCommitMCPPort()
	}
	if cfg.dialog == aiDialogNone && cfg.mcpListenHostEditing && id != hitAISetMCPListenHost {
		state.aiCommitMCPListenHost()
	}
	if cfg.dialog == aiDialogNone && cfg.agentCmdEditing && id != hitAISetAgentCommand {
		state.aiCommitAgentCommand()
	}
	if cfg.dialog == aiDialogNone && cfg.stepsEditing && id != hitAISetStepsValue && id != hitAISetStepsMinus && id != hitAISetStepsPlus {
		state.aiCommitSteps()
	}
	if cfg.dialog == aiDialogNone && cfg.targetLimitEdit.editing && id != hitAISetTargetLimitValue && id != hitAISetTargetLimitMinus && id != hitAISetTargetLimitPlus {
		state.aiCommitTargetLimit()
	}
	if cfg.dialog != aiDialogNone {
		state.aiDialogClick(id)
		return true // nothing behind a dialog is reachable
	}
	if !tree.Within(id.Scope(), aiSettingsHits) {
		return false
	}
	switch {
	case id == hitAISetTargetLimitMinus:
		state.aiTargetLimitBy(-1)
	case id == hitAISetTargetLimitPlus:
		state.aiTargetLimitBy(1)
	case id == hitAISetTargetLimitValue:
		state.aiBeginTargetLimitEdit()
	case id == hitAISetStepsMinus:
		state.aiStepBy(-1)
	case id == hitAISetStepsPlus:
		state.aiStepBy(1)
	case id == hitAISetStepsValue:
		state.aiBeginStepsEdit()
	case id == hitAICLILogin:
		if provider, ok := state.aiSelectedProvider(); ok {
			state.aiStartCLILogin(provider.ID, false)
		}
	case id == hitAICLIDevice:
		if provider, ok := state.aiSelectedProvider(); ok {
			state.aiStartCLILogin(provider.ID, true)
		}
	case id == hitAICLIRecheck:
		if provider, ok := state.aiSelectedProvider(); ok {
			state.aiCheckCLIAuth(provider)
		}
	case id == hitAISetProviderAdd:
		state.aiOpenProviderForm("")
	case id == hitAISetProviderImport:
		state.aiOpenImport()
	case id.Scope() == hitAISetProviderRow:
		index, _ := id.In(hitAISetProviderRow)
		state.aiSelectProvider(index)
	case id.Scope() == hitAISetProviderSwitch:
		index, _ := id.In(hitAISetProviderSwitch)
		state.aiToggleProvider(index)
	case id.Scope() == hitAISetProviderEdit:
		if index, _ := id.In(hitAISetProviderEdit); index < len(state.ai.providers) {
			state.aiOpenProviderForm(state.ai.providers[index].ID)
		}
	case id.Scope() == hitAISetProviderUse:
		index, _ := id.In(hitAISetProviderUse)
		state.aiUseProvider(index)
	case id.Scope() == hitAISetProviderDelete:
		if index, _ := id.In(hitAISetProviderDelete); index < len(state.ai.providers) {
			cfg.deleteID, cfg.dialog = state.ai.providers[index].ID, aiDialogDelete
		}
	case id == hitAISetFetchModels:
		state.aiFetchModels()
	case id == hitAISetModelProbeAll:
		if selected, ok := state.aiSelectedProvider(); ok && cfg.probeCancel != nil && cfg.probingProvider == selected.ID && cfg.probingModel == "" {
			state.aiProbeAllModels()
		} else {
			cfg.dialog = aiDialogProbe
		}
	case id.Scope() == hitAISetModelProbe:
		index, _ := id.In(hitAISetModelProbe)
		state.aiProbeSingleModel(index)
	case id == hitAISetModelAdd:
		state.aiAddModel()
	case id == hitAISetModelsExpand:
		cfg.modelsExpanded = !cfg.modelsExpanded
		state.aiSettingsChanged()
	case id.Scope() == hitAISetModelDelete:
		row, _ := id.In(hitAISetModelDelete)
		state.aiDeleteModel(row)
	case id == hitAISetModelsClear:
		if provider, ok := state.aiSelectedProvider(); ok {
			cfg.deleteID = provider.ID
			cfg.dialog = aiDialogClearModels
		}
	case id.Scope() == hitAISetModelUse:
		index, _ := id.In(hitAISetModelUse)
		state.aiUseModel(index)
	case id.Scope() == hitAISetModelSwitch:
		index, _ := id.In(hitAISetModelSwitch)
		state.aiToggleModel(index)
	case id.Scope() == hitAISetModelReasoning:
		row, _ := id.In(hitAISetModelReasoning)
		state.aiOpenModelReasoning(row)
	case id == hitAISetRedact:
		state.aiPut("ai.redact", onOff(!state.ai.settings.redact))
	case id == hitAISaveInstructions:
		if utf8.RuneCountInString(cfg.instructions) <= agent.MaxInstructionRunes {
			state.aiPut("ai.instructions", cfg.instructions)
		}
	case id == hitAISaveMCPBlocklist:
		state.saveMCPCommandBlocklist()
	case id == hitAISetHistory:
		state.aiPut("ai.history", onOff(!state.ai.settings.keepHistory))
	case id == hitAISetClearHistory:
		if !state.ai.anyBusy() {
			cfg.dialog = aiDialogClear
		}
	case id == hitAISetMCPEnabled:
		state.setMCPEnabled(!state.ai.settings.mcpEnabled)
	case id == hitAISetMCPQuiet:
		state.aiPut(mcpQuietApprovalSetting, onOff(!state.ai.settings.mcpQuietApproval))
	case id == hitAISetMCPPort:
		state.aiBeginMCPPortEdit()
	case id == hitAISetMCPListenHost:
		state.aiBeginMCPListenHostEdit()
	case id == hitAISetAgentCommand:
		state.aiBeginAgentCommandEdit()
	case id == hitAISetMCPTransferChoose:
		state.chooseDesktopMCPTransferRoot()
	case id == hitAISetMCPTransferEdit:
		state.editDesktopMCPTransferRoot()
	case id == hitAISetMCPTransferClear:
		state.aiPut(desktopTransferRootSetting, "")
	case state.aiAgentClick(id):
	case id == hitAISetMCPCopy || id == hitAISetMCPCopyEntry:
		entry := id == hitAISetMCPCopyEntry
		if state.aiMCPLocalReady() && (!entry || cfg.mcpClient.serverPath() != "") {
			state.aiCopyMCP(id, aiMCPConfig(cfg.mcpClient, state.aiMCPURL(), state.ai.mcpToken, entry))
		}
	case id == hitAISetMCPCopyURL:
		if state.aiMCPLocalReady() {
			state.aiCopyMCP(id, state.aiMCPURL())
		}
	case id == hitAISetMCPCopyToken:
		state.aiCopyMCP(id, state.ai.mcpToken)
	case id == hitAISetMCPReset:
		if browserPlatform() {
			if state.ai.settings.mcpEnabled && state.replaceWebToken(mcp.GenerateToken()) {
				cfg.tokenReset = true
			}
			return true
		}
		// An empty token makes the application create a fresh one when it next
		// reconfigures the server.
		if state.aiPut("ai.mcp.token", "") {
			cfg.tokenReset = true
			state.ai.mcpToken = "" // Wait for the hub to publish the replacement.
		}
	default:
		return false
	}
	return true
}

func (state *State) setMCPEnabled(on bool) bool {
	value := onOff(on)
	if browserPlatform() {
		value = "off"
		if on {
			value = mcp.GenerateToken()
		}
		state.ai.cfg.tokenReset = false
		return state.replaceWebToken(value)
	}
	return state.aiPut(mcpSwitchKey(), value)
}

// A reset in a stale tab must never re-enable a service disabled elsewhere.
func (state *State) replaceWebToken(next string) bool {
	db, err := state.aiStore()
	if err == nil {
		var changed bool
		changed, err = db.CompareAndSwapSetting(webTokenSetting, state.ai.settings.webToken, next)
		if err == nil {
			state.aiWrote()
			if !changed {
				state.ai.cfg.notice = state.messages.ActionFeedback.SaveFailed
			}
			return changed
		}
	}
	state.ai.cfg.notice = state.aiScrub(err.Error(), "")
	return false
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

func (state *State) aiDialogClick(id gfx.ID) {
	cfg := &state.ai.cfg
	switch cfg.dialog {
	case aiDialogCLILogin:
		if id == hitAISetFormDismiss || id == hitAISetFormClose || id == hitAISetFormCancel {
			state.aiStopCLILogin()
		}
	case aiDialogCLIConfirm:
		switch id {
		case hitAISetConfirmCancel:
			state.aiCloseDialog()
		case hitAISetConfirmAction:
			id, device := cfg.loginID, cfg.loginDevice
			state.aiBeginCLILogin(id, device)
		}
	case aiDialogProvider:
		switch {
		case id == hitAISetFormClose, id == hitAISetFormCancel:
			state.aiCloseDialog()
		case id == hitAISetFormSubmit:
			state.aiSubmitProvider()
		case id == hitAISetFormPreset:
			cfg.presetOpen = !cfg.presetOpen
			cfg.presetFocus = cfg.presetOpen
		case id.Scope() == hitAISetPresetRow:
			if index, ok := id.In(hitAISetPresetRow); ok {
				state.aiChoosePreset(index)
				cfg.presetOpen = false
			}
		case id == hitAISetFormHeaderAdd:
			state.aiTrimHeaderRows()
			cfg.headers = append(cfg.headers, state.aiNewHeaderRow("", ""))
		case id.Scope() == hitAISetFormHeaderRemove:
			if index, ok := id.In(hitAISetFormHeaderRemove); ok && index < len(cfg.headers) {
				cfg.headers = slices.Delete(cfg.headers, index, index+1)
			}
		}
	case aiDialogDelete:
		switch id {
		case hitAISetConfirmCancel:
			state.aiCloseDialog()
		case hitAISetConfirmAction:
			state.aiDeleteProvider(cfg.deleteID)
			state.aiCloseDialog()
		}
	case aiDialogClearModels:
		switch id {
		case hitAISetConfirmCancel:
			state.aiCloseDialog()
		case hitAISetConfirmAction:
			state.aiClearModels(cfg.deleteID)
			state.aiCloseDialog()
		}
	case aiDialogClear:
		switch id {
		case hitAISetConfirmCancel:
			state.aiCloseDialog()
		case hitAISetConfirmAction:
			state.aiCloseDialog()
			state.aiClearHistory()
		}
	case aiDialogMCPAllowAll:
		switch id {
		case hitAISetConfirmCancel:
			state.aiCloseDialog()
		case hitAISetConfirmAction:
			if state.aiPut(mcpModeKey(), "allow-all") {
				state.aiCloseDialog()
			}
		}
	case aiDialogAgentAllowAll:
		switch id {
		case hitAISetConfirmCancel:
			state.aiCloseDialog()
		case hitAISetConfirmAction:
			if state.aiPut(agentModeSetting, AgentModeAllowAll) {
				state.aiCloseDialog()
			}
		}
	case aiDialogRouteRule:
		if id == hitAISetFormClose || id == hitAISetFormCancel {
			state.aiCloseDialog()
		}
	case aiDialogProbe:
		switch id {
		case hitAISetFormClose, hitAISetFormCancel:
			state.aiCloseDialog()
		case hitAISetProbeStart:
			// A probe already running is replaced, not treated as the cancel
			// the probe-all button means.
			state.aiCancelProbe()
			state.aiCloseDialog()
			state.aiProbeAllModels()
		}
	case aiDialogModelReasoning:
		switch id {
		case hitAISetFormClose, hitAISetReasoningClose, hitAISetReasoningCancel:
			state.aiCloseDialog()
		case hitAISetReasoningSave:
			state.aiSaveModelReasoning()
		}
	case aiDialogImport:
		state.aiImportDialogClick(id)
	}
}

// aiImportDialogClick handles the import dialog's three steps.
func (state *State) aiImportDialogClick(id gfx.ID) {
	cfg := &state.ai.cfg
	switch cfg.importStep {
	case aiImportSources:
		switch {
		case id == hitAISetFormDismiss || id == hitAISetFormClose || id == hitAISetImportClose:
			state.aiCloseDialog()
		case id.Scope() == hitAISetImportSource:
			if index, ok := id.In(hitAISetImportSource); ok {
				state.aiImportUseSource(index)
			}
		case id == hitAISetImportChoose:
			state.aiImportChooseFile()
		}
	case aiImportPreview:
		switch {
		case id == hitAISetFormDismiss || id == hitAISetFormClose:
			state.aiCloseDialog()
		case id == hitAISetImportBack:
			state.aiImportBack()
		case id == hitAISetImportApply:
			state.aiImportApply()
		case id.Scope() == hitAISetImportRow:
			if index, ok := id.In(hitAISetImportRow); ok {
				state.aiImportToggle(index)
			}
		}
	case aiImportDone:
		if id == hitAISetFormDismiss || id == hitAISetFormClose || id == hitAISetImportClose {
			state.aiCloseDialog()
		}
	}
}

// aiCloseDialog closes the open dialog and forgets what was typed in it, the
// API key first of all.
func (state *State) aiCloseDialog() {
	cfg := &state.ai.cfg
	cfg.dialog, cfg.editID, cfg.deleteID, cfg.formErr, cfg.hadKey = aiDialogNone, "", "", "", false
	cfg.loginCheck, cfg.loginID, cfg.loginDevice = nil, "", false
	cfg.keySaved, cfg.savedKey = false, ""
	cfg.formFocus = aiFormFocusNone
	cfg.notice = ""
	cfg.name, cfg.baseURL, cfg.modelsURL, cfg.proxyURL, cfg.apiKey = text.Editor{}, text.Editor{}, text.Editor{}, text.Editor{}, text.Editor{}
	cfg.headers, cfg.savedHeaders, cfg.headersUnread = nil, nil, false
	cfg.cliPath, cfg.authStyle, cfg.apiFormat = text.Editor{}, "", ""
	cfg.cliAutoPath, cfg.cliPathMissing = "", false
	cfg.proxyHadPassword = false
	cfg.formKeyShown = false
	cfg.presetOpen, cfg.presetFocus = false, false
	// The import candidates hold credentials in memory; closing the dialog is
	// also how they are forgotten.
	cfg.importStep, cfg.importErr = aiImportSources, ""
	cfg.importSources, cfg.importCandidates, cfg.importSelected = nil, nil, nil
	cfg.importResult = aiImportResult{}
	cfg.reasoningModelName, cfg.reasoningProviderID = "", ""
	cfg.reasoningMode, cfg.reasoningPreset = 0, 0
	cfg.reasoningDefault, cfg.reasoningAutoDefault = "", ""
}

func (state *State) aiSettingsPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	if state.ai.login != nil && event.Target == hitAICLILoginTerminal {
		return gfx.EventResult{Handled: true, Focus: hitAICLILoginTerminal}, true
	}
	// Pressing the step field selects the count as a whole and keeps the
	// runtime from placing a caret inside it: typing replaces the value.
	if state.aiSettingsVisible() && state.ai.cfg.dialog == aiDialogNone &&
		event.Kind == gfx.PointerDown && event.Target == hitAISetTargetLimitValue &&
		(event.Button == gfx.PointerButtonPrimary || event.Button == gfx.PointerButtonNone) {
		state.aiBeginTargetLimitEdit()
		return gfx.EventResult{Focus: hitAISetTargetLimitValue, FocusVisible: true, Handled: true, Repaint: true}, true
	}
	if state.aiSettingsVisible() && state.ai.cfg.dialog == aiDialogNone &&
		event.Kind == gfx.PointerDown && event.Target == hitAISetStepsValue &&
		(event.Button == gfx.PointerButtonPrimary || event.Button == gfx.PointerButtonNone) {
		state.aiBeginStepsEdit()
		return gfx.EventResult{Focus: hitAISetStepsValue, FocusVisible: true, Handled: true, Repaint: true}, true
	}
	if state.aiSettingsVisible() && state.ai.cfg.dialog == aiDialogNone &&
		event.Kind == gfx.PointerDown && event.Target == hitAISetMCPPort &&
		(event.Button == gfx.PointerButtonPrimary || event.Button == gfx.PointerButtonNone) {
		state.aiBeginMCPPortEdit()
		return gfx.EventResult{Focus: hitAISetMCPPort, FocusVisible: true, Handled: true, Repaint: true}, true
	}
	if state.aiSettingsVisible() && state.ai.cfg.dialog == aiDialogNone &&
		event.Kind == gfx.PointerDown && event.Target == hitAISetMCPListenHost &&
		(event.Button == gfx.PointerButtonPrimary || event.Button == gfx.PointerButtonNone) {
		state.aiBeginMCPListenHostEdit()
		return gfx.EventResult{Focus: hitAISetMCPListenHost, FocusVisible: true, Handled: true, Repaint: true}, true
	}
	if state.aiSettingsVisible() && state.ai.cfg.dialog == aiDialogNone &&
		event.Kind == gfx.PointerDown && event.Target == hitAISetAgentCommand &&
		(event.Button == gfx.PointerButtonPrimary || event.Button == gfx.PointerButtonNone) {
		state.aiBeginAgentCommandEdit()
		return gfx.EventResult{Focus: hitAISetAgentCommand, FocusVisible: true, Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{}, false
}

func (state *State) aiSettingsScroll(event gfx.ScrollEvent) (gfx.EventResult, bool) {
	if state.ai.login != nil && state.ai.cfg.dialog == aiDialogCLILogin {
		_, rows := state.ai.login.term.screen.Size()
		state.ai.login.term.screen.Scroll(int(event.StepYIn(state.cellHeight, float32(rows)*state.cellHeight) / max(state.cellHeight, 1)))
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{}, false
}

func (state *State) aiSettingsKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.ai.login != nil && state.ai.cfg.dialog == aiDialogCLILogin {
		if event.Key == gfx.KeyEscape {
			state.aiStopCLILogin()
			return gfx.EventResult{Handled: true, Repaint: true}, true
		}
		return state.aiCLILoginKey(event), true
	}
	if !state.aiSettingsVisible() {
		return gfx.EventResult{}, false
	}
	cfg := &state.ai.cfg
	if cfg.dialog == aiDialogMCPAllowAll || cfg.dialog == aiDialogAgentAllowAll || cfg.dialog == aiDialogCLIConfirm {
		return gfx.EventResult{}, false // the alert's focus trap owns its keys
	}
	if cfg.dialog == aiDialogNone {
		if cfg.targetLimitEdit.editing && event.Target != hitAISetTargetLimitValue {
			state.aiCommitTargetLimit()
		}
		if cfg.targetLimitEdit.editing && event.Target == hitAISetTargetLimitValue {
			if event.Key == gfx.KeyTab {
				state.aiCommitTargetLimit()
			}
			switch event.Key {
			case gfx.KeyEnter:
				state.aiCommitTargetLimit()
				return gfx.EventResult{Handled: true, Repaint: true}, true
			case gfx.KeyEscape:
				cfg.targetLimitEdit.editing = false
				cfg.targetLimitEdit.input = newNumberInput("", 2)
				return gfx.EventResult{Handled: true, Repaint: true}, true
			}
		}
		if cfg.mcpPortEditing && event.Target != hitAISetMCPPort {
			state.aiCommitMCPPort()
		}
		if cfg.mcpPortEditing && event.Target == hitAISetMCPPort {
			if event.Key == gfx.KeyTab {
				state.aiCommitMCPPort()
			}
			switch event.Key {
			case gfx.KeyEnter:
				state.aiCommitMCPPort()
				return gfx.EventResult{Handled: true, Repaint: true}, true
			case gfx.KeyEscape:
				cfg.mcpPortEditing, cfg.mcpPortInput, cfg.mcpPortError = false, newMCPPortInput(""), false
				return gfx.EventResult{Handled: true, Repaint: true}, true
			}
		}
		if cfg.mcpListenHostEditing && event.Target != hitAISetMCPListenHost {
			state.aiCommitMCPListenHost()
		}
		if cfg.mcpListenHostEditing && event.Target == hitAISetMCPListenHost {
			if event.Key == gfx.KeyTab {
				state.aiCommitMCPListenHost()
			}
			switch event.Key {
			case gfx.KeyEnter:
				state.aiCommitMCPListenHost()
				return gfx.EventResult{Handled: true, Repaint: true}, true
			case gfx.KeyEscape:
				cfg.mcpListenHostEditing, cfg.mcpListenHostInput, cfg.mcpListenHostError = false, newMCPListenHostInput(""), false
				return gfx.EventResult{Handled: true, Repaint: true}, true
			}
		}
		if cfg.agentCmdEditing && event.Target != hitAISetAgentCommand {
			state.aiCommitAgentCommand()
		}
		if cfg.agentCmdEditing && event.Target == hitAISetAgentCommand {
			if event.Key == gfx.KeyTab {
				state.aiCommitAgentCommand()
			}
			switch event.Key {
			case gfx.KeyEnter:
				state.aiCommitAgentCommand()
				return gfx.EventResult{Handled: true, Repaint: true}, true
			case gfx.KeyEscape:
				cfg.agentCmdEditing, cfg.agentCmdInput = false, newAgentCommandInput("")
				return gfx.EventResult{Handled: true, Repaint: true}, true
			}
		}
		if cfg.stepsEditing && event.Target != hitAISetStepsValue {
			state.aiCommitSteps()
		}
		if cfg.stepsEditing && event.Target == hitAISetStepsValue {
			if event.Key == gfx.KeyTab {
				// Leaving the field keeps what was typed, and Tab still moves on.
				state.aiCommitSteps()
			}
			switch event.Key {
			case gfx.KeyEnter:
				state.aiCommitSteps()
				return gfx.EventResult{Handled: true, Repaint: true}, true
			case gfx.KeyEscape:
				cfg.stepsEditing, cfg.stepsInput = false, text.Editor{}
				return gfx.EventResult{Handled: true, Repaint: true}, true
			}
		}
		if event.Target == hitAISetModelSearch && event.Key == gfx.KeyEscape {
			if _, composing := cfg.modelSearch.Composition(); composing {
				return gfx.EventResult{Handled: true}, true
			}
			if cfg.modelSearch.RuneCount() > 0 {
				cfg.modelSearch = newModelSearch()
				cfg.modelSearchLast = ""
				cfg.modelsExpanded = false
				return gfx.EventResult{Handled: true, Repaint: true, Focus: hitAISetModelSearch}, true
			}
		}
	}
	if event.Key == gfx.KeyEnter && !event.Repeat {
		switch {
		case cfg.dialog == aiDialogProvider && (event.Target == hitAISetFormName || event.Target == hitAISetFormURL || event.Target == hitAISetFormModelsURL || event.Target == hitAISetFormProxy || event.Target == hitAISetFormKey || event.Target == hitAISetFormCLIPath || event.Target.Scope() == hitAISetFormHeader || event.Target.Scope() == hitAISetFormHeaderValue):
			state.aiSubmitProvider()
			return gfx.EventResult{Handled: true, Repaint: true}, true
		case cfg.dialog == aiDialogNone && event.Target == hitAISetModelInput:
			state.aiAddModel()
			return gfx.EventResult{Handled: true, Repaint: true}, true
		}
	}
	return gfx.EventResult{}, false
}

func (state *State) aiSettingsEditor(hit gfx.ID) *text.Editor {
	if !state.aiSettingsVisible() || !tree.Within(hit.Scope(), aiSettingsHits) {
		return nil
	}
	cfg := &state.ai.cfg
	switch {
	case cfg.dialog == aiDialogProvider && hit == hitAISetFormName:
		return &cfg.name
	case cfg.dialog == aiDialogProvider && hit == hitAISetFormCLIPath && store.IsCLIKind(cfg.kind):
		return &cfg.cliPath
	case cfg.dialog == aiDialogProvider && hit == hitAISetFormURL && !store.IsCLIKind(cfg.kind):
		return &cfg.baseURL
	case cfg.dialog == aiDialogProvider && hit == hitAISetFormModelsURL && !store.IsCLIKind(cfg.kind):
		return &cfg.modelsURL
	case cfg.dialog == aiDialogProvider && hit == hitAISetFormProxy && !store.IsCLIKind(cfg.kind):
		return &cfg.proxyURL
	case cfg.dialog == aiDialogProvider && hit == hitAISetFormKey && !store.IsCLIKind(cfg.kind):
		return &cfg.apiKey
	case hit == hitAISetMCPPort:
		return &cfg.mcpPortInput
	case hit == hitAISetMCPListenHost:
		return &cfg.mcpListenHostInput
	case hit == hitAISetAgentCommand:
		return &cfg.agentCmdInput
	}
	return nil
}

func (state *State) saveMCPCommandBlocklist() {
	cfg := &state.ai.cfg
	source := cfg.mcpBlocklist
	if strings.TrimSpace(source) == "" {
		source = ""
	}
	if _, err := gate.ParseCommandBlocklist(source); err != nil {
		cfg.mcpRuleError = fmt.Sprintf(state.messages.AISettings.MCPBlocklistInvalid, err)
		cfg.mcpRuleErrorDraft = cfg.mcpBlocklist
		return
	}
	cfg.mcpRuleError = ""
	if state.aiPut(mcpCommandBlocklistSetting, source) {
		cfg.mcpBlocklist = source
	} else {
		cfg.mcpRuleError = cfg.notice
		cfg.mcpRuleErrorDraft = cfg.mcpBlocklist
		cfg.notice = ""
	}
}

// aiPut stores one setting, reads everything back and tells the application.
// It reports whether the value was stored.
func (state *State) aiPut(key, value string) bool {
	db, err := state.aiStore()
	if err == nil {
		err = db.SetSetting(key, value)
	}
	if err != nil {
		state.ai.cfg.notice = state.aiScrub(err.Error(), "")
		return false
	}
	state.aiWrote()
	return true
}

// aiWrote follows every change to the database made from this page.
func (state *State) aiWrote() {
	state.reloadAI()

	state.aiSettingsChanged()
}

// aiScrub removes an API key from text about to be shown. The libraries already
// keep keys out of their errors; this is the second lock.
func (state *State) aiScrub(message, key string) string {
	message = state.aiCLIError(message)
	if len(key) >= 4 {
		message = strings.ReplaceAll(message, key, "***")
	}
	return message
}

// aiInspectedProviderID returns the provider ID currently shown in AI settings,
// falling back to cfg.selected when no provider list is populated.
func (state *State) aiInspectedProviderID() string {
	if provider, ok := state.aiSelectedProvider(); ok {
		return provider.ID
	}
	return state.ai.cfg.selected
}

// aiSelectedProvider lists the inspected provider, the default model's provider,
// or the first configured provider.
func (state *State) aiSelectedProvider() (store.Provider, bool) {
	providers := state.ai.providers
	for _, provider := range providers {
		if provider.ID == state.ai.cfg.selected {
			return provider, true
		}
	}
	if provider, ok := state.aiProviderByID(state.ai.settings.defaultProvider); ok {
		return provider, true
	}
	defaultProvider, _ := state.aiDefaultModel()
	for _, provider := range providers {
		if provider.ID == defaultProvider {
			return provider, true
		}
	}
	if len(providers) > 0 {
		return providers[0], true
	}
	return store.Provider{}, false
}

func (state *State) aiSelectProvider(index int) {
	if index >= len(state.ai.providers) {
		return
	}
	state.aiInspectProvider(state.ai.providers[index].ID)
	state.aiAutoFetchModels()
}

// aiUseProvider makes its saved model the default for new conversations.
func (state *State) aiUseProvider(index int) {
	if index >= len(state.ai.providers) {
		return
	}
	provider := state.ai.providers[index]
	if !provider.Enabled || state.aiProviderModel(provider) == "" {
		return
	}
	db, err := state.aiStore()
	if err == nil {
		err = db.SetPreferredProvider(provider.ID)
	}
	if err != nil {
		state.ai.cfg.notice = state.aiScrub(err.Error(), provider.APIKey)
		return
	}
	state.reloadAISettings()
	state.aiSettingsChanged()
}

// aiInspectProvider resets the model panel when it switches to another provider.
func (state *State) aiInspectProvider(providerID string) {
	cfg := &state.ai.cfg
	if cfg.selected != providerID {
		cfg.loginCheck = nil
		state.cancelAIFetch()
		cfg.selected, cfg.modelsExpanded, cfg.modelErr = providerID, false, ""
		cfg.probeErrModel = ""
		cfg.fetched, cfg.fetchErr, cfg.fetchUnsupported = false, "", false
		cfg.modelInput = newModelInput()
		cfg.modelSearch, cfg.modelSearchLast = newModelSearch(), ""
		cfg.modelFilter = aiModelFilterAll
	}
}

func (state *State) aiProviderByID(id string) (store.Provider, bool) {
	for _, provider := range state.ai.providers {
		if provider.ID == id {
			return provider, true
		}
	}
	return store.Provider{}, false
}

func (state *State) aiToggleProvider(index int) {
	if index >= len(state.ai.providers) {
		return
	}
	provider := state.ai.providers[index]
	provider.Enabled = !provider.Enabled
	db, err := state.aiStore()
	if err == nil {
		err = db.SaveProvider(provider)
	}
	if err != nil {
		state.ai.cfg.notice = state.aiScrub(err.Error(), provider.APIKey)
		return
	}
	state.aiWrote()
}

// aiOpenProviderForm opens the provider dialog for a new provider (id empty)
// or to edit one. Editing puts the saved key in the field, masked, as the host
// dialog does with a saved password; the field's eye button shows it.
func (state *State) aiOpenProviderForm(id string) {
	cfg := &state.ai.cfg
	if _, err := state.aiStore(); err != nil {
		return
	}
	state.aiCloseDialog()
	cfg.dialog, cfg.kind, cfg.preset = aiDialogProvider, store.KindOpenAI, aiPresetCustom
	cfg.presetName = ""
	cfg.formFocus = aiFormFocusNone
	cfg.formAutoModels = aiFormAutoModelsOn
	cfg.name.Restrict(printableLine, 64)
	// The importer accepts a base URL up to MaxURLRunes; the editor must not
	// silently shorten such a provider when it is opened for an unrelated edit.
	cfg.baseURL.Restrict(printableLine, aiproviderimport.MaxURLRunes)
	cfg.modelsURL.Restrict(printableLine, aiproviderimport.MaxURLRunes)
	cfg.proxyURL.Restrict(printableLine, aiproviderimport.MaxURLRunes)
	cfg.apiKey.Restrict(printableLine, 600)
	cfg.cliPath.Restrict(printableLine, 4096)
	if id == "" {
		state.aiResetHeaderRows(nil)
		return
	}
	provider, ok := state.aiProviderByID(id)
	if !ok {
		cfg.dialog = aiDialogNone
		return
	}
	cfg.editID, cfg.kind, cfg.hadKey = provider.ID, provider.Kind, provider.HasKey
	cfg.proxyHadPassword = provider.HasProxyPassword
	cfg.authStyle, cfg.apiFormat = provider.AuthStyle, provider.APIFormat
	if !provider.AutoModels {
		cfg.formAutoModels = aiFormAutoModelsOff
	}
	cfg.name.Insert(provider.Name)
	cfg.baseURL.Insert(provider.BaseURL)
	cfg.modelsURL.Insert(provider.ModelsURL)
	cfg.proxyURL.Insert(provider.ProxyURL)
	headers, read := state.aiHeaderRowsForForm(provider)
	cfg.headersUnread = !read
	state.aiResetHeaderRows(headers)
	cfg.cliPath.Insert(provider.CLIPath)
	if provider.HasKey && !store.IsCLIKind(provider.Kind) {
		state.prefillProviderKey(provider.ID)
	}
	state.aiDiscoverCLIPath()
}

// prefillProviderKey puts a provider's saved key into the open edit form, as the
// host dialog prefills a saved password: the field is masked, the eye button
// shows it, and emptying it removes the key. A vault that cannot answer leaves
// the field empty, which saving reads as "keep what is saved".
func (state *State) prefillProviderKey(providerID string) {
	cfg := &state.ai.cfg
	opened := state.secrets.vault
	// An empty vault has nothing to read; asking it would still open the key
	// store for a key that does not exist yet.
	if opened == nil || opened.Len() == 0 || opened.NeedsConversion() {
		return
	}
	value, found, err := opened.Get(aiKeySecretName(providerID))
	if err != nil || !found || value == "" {
		return
	}
	cfg.apiKey.Insert(value)
	cfg.keySaved, cfg.savedKey = true, value
}

// aiHeaderRowsForForm leaves unavailable values blank and reports whether they
// are known, so a blank placeholder cannot overwrite a saved value.
func (state *State) aiHeaderRowsForForm(provider store.Provider) ([]store.ProviderHeader, bool) {
	if !provider.HasHeaderValues {
		return provider.Headers, true
	}
	opened := state.secrets.vault
	if opened != nil && opened.Len() != 0 && !opened.NeedsConversion() {
		if headers, read := aiReadHeaderValues(provider, opened.Get); read {
			return headers, true
		}
	}
	return provider.Headers, false
}

// aiKeepUnreadHeaderValues treats an existing blank field like an unread API
// key. Preserve its latest value if the vault is now readable. An explicit
// replacement or row removal can proceed without reading the old value.
func (state *State) aiKeepUnreadHeaderValues(provider store.Provider, headers []store.ProviderHeader) bool {
	var saved []store.ProviderHeader
	for i, header := range headers {
		matches := func(other store.ProviderHeader) bool {
			return strings.EqualFold(header.Name, other.Name)
		}
		if header.Value != "" || !slices.ContainsFunc(state.ai.cfg.savedHeaders, matches) {
			continue
		}
		if saved == nil {
			var read bool
			saved, read = state.aiHeaderRowsForForm(provider)
			if !read {
				return false
			}
		}
		j := slices.IndexFunc(saved, matches)
		if j < 0 {
			return false
		}
		headers[i].Value = saved[j].Value
	}
	return true
}

// aiResetHeaderRows fills the form's header rows from the provider's headers,
// one editor pair per saved header. No blank row is kept ready: the add
// button appends one, and saving drops a pair whose name is empty.
func (state *State) aiResetHeaderRows(headers []store.ProviderHeader) {
	cfg := &state.ai.cfg
	cfg.headers, cfg.savedHeaders = nil, nil
	for _, h := range headers {
		row := state.aiNewHeaderRow(h.Name, h.Value)
		cfg.headers = append(cfg.headers, row)
		cfg.savedHeaders = append(cfg.savedHeaders, store.ProviderHeader{Name: row.name.String(), Value: row.value.String()})
	}
}

// aiNewHeaderRow makes one editable header pair with its restrictions set
// and its field handles bound. The handles point at the row's own editors;
// rows are kept as pointers, so they never go stale on add or remove.
func (state *State) aiNewHeaderRow(name, value string) *aiHeaderRow {
	row := &aiHeaderRow{}
	row.name.Restrict(headerNameRune, 128)
	row.value.Restrict(headerValueRune, 2048)
	row.name.Insert(name)
	row.value.Insert(value)
	row.nameField.Bind(&row.name)
	row.valueField.Bind(&row.value)
	return row
}

// aiTrimHeaderRows drops the trailing blank rows the add button keeps ready,
// so the form shows the rows the headers use.
func (state *State) aiTrimHeaderRows() {
	cfg := &state.ai.cfg
	for len(cfg.headers) > 0 && cfg.headers[len(cfg.headers)-1].name.String() == "" && cfg.headers[len(cfg.headers)-1].value.String() == "" {
		cfg.headers = cfg.headers[:len(cfg.headers)-1]
	}
}

// printableLine accepts what a one-line field may hold: no control characters
// and no line breaks, so a pasted key never carries a trailing newline.
func printableLine(r rune) bool { return !unicode.IsControl(r) }

// headerNameRune accepts what a header name may hold: a bare token, no colon,
// no space, no control or non-ASCII rune. The store rejects the rest.
func headerNameRune(r rune) bool {
	return r < 0x7f && httpguts.ValidHeaderFieldName(string(r))
}

// headerValueRune accepts what a header value may hold: printable runes and
// spaces, no control characters and no line breaks.
func headerValueRune(r rune) bool {
	return !unicode.IsControl(r)
}

// modelNameRune accepts what a model name may hold.
func modelNameRune(r rune) bool { return !unicode.IsControl(r) && !unicode.IsSpace(r) }

func newProviderID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "p" + strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return "p" + hex.EncodeToString(b[:])
}

// validBaseURL reports whether raw is an http or https address with a host and
// no credentials in it.
func validBaseURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return false
	}
	return parsed.Scheme == "http" || parsed.Scheme == "https"
}

func (state *State) aiSubmitProvider() {
	cfg := &state.ai.cfg
	m := state.messages.AISettings
	name := strings.TrimSpace(cfg.name.String())
	base := strings.TrimSpace(cfg.baseURL.String())
	modelsURL := strings.TrimSpace(cfg.modelsURL.String())
	proxyRaw := strings.TrimSpace(cfg.proxyURL.String())
	key := strings.TrimSpace(cfg.apiKey.String())
	cliProvider := store.IsCLIKind(cfg.kind)
	proxyAddress, proxyPassword, proxyOK := llm.ParseProxyURL(proxyRaw)
	if cliProvider {
		base, modelsURL, proxyRaw, key = "", "", "", ""
		proxyAddress, proxyPassword, proxyOK = "", "", true
	}
	// The header rows: pairs with a name carry, blank rows are dropped, and a
	// name that is not a bare token sends the user back to its row.
	var headers []store.ProviderHeader
	for i, row := range cfg.headers {
		headerName := strings.TrimSpace(row.name.String())
		headerValue := row.value.String()
		if headerName == "" {
			continue
		}
		if !httpguts.ValidHeaderFieldName(headerName) {
			cfg.formErr = m.ErrFormHeader
			cfg.formFocus = aiFormFocusHeaderNames(i)
			return
		}
		headers = append(headers, store.ProviderHeader{Name: headerName, Value: headerValue})
	}
	headersChanged := !slices.Equal(headers, cfg.savedHeaders)
	// keepsKey is an empty field on a provider whose saved key the form could
	// not read (a vault it could not open): that is "keep what is saved", not
	// "no key". An empty field on a form that showed the key is the user
	// removing it. keyChanged is false when the field still holds what it was
	// filled with, so saving leaves the vault alone.
	keepsKey := !cliProvider && key == "" && cfg.hadKey && !cfg.keySaved
	keyChanged := key != cfg.savedKey
	switch {
	case name == "":
		cfg.formErr = m.ErrFormName
		cfg.formFocus = aiFormFocusName
		return
	case !cliProvider && base != "" && !validBaseURL(base):
		cfg.formErr = m.ErrFormBaseURL
		cfg.formFocus = aiFormFocusURL
		return
	case !cliProvider && modelsURL != "" && !validBaseURL(modelsURL):
		cfg.formErr = m.ErrFormModelsURL
		cfg.formFocus = aiFormFocusModelsURL
		return
	case !cliProvider && !proxyOK:
		cfg.formErr = m.ErrFormProxyURL
		cfg.formFocus = aiFormFocusProxy
		return
	case !cliProvider && base == "" && key == "" && !keepsKey:
		cfg.formErr = m.ErrFormKey
		cfg.formFocus = aiFormFocusKey
		return
	}
	provider := store.Provider{
		ID: cfg.editID, Name: name, Kind: cfg.kind, BaseURL: base, ModelsURL: modelsURL,
		ProxyURL: proxyAddress, APIKey: key, HasKey: key != "", Enabled: true,
		Headers: headers, HasHeaderValues: len(headers) > 0,
	}
	if cliProvider {
		provider.CLIPath = strings.TrimSpace(cfg.cliPath.String())
		if provider.CLIPath == cfg.cliAutoPath {
			provider.CLIPath = ""
		}
	} else if cfg.kind == store.KindAnthropic {
		provider.AuthStyle = cfg.authStyle
	} else {
		provider.APIFormat = cfg.apiFormat
	}
	if !cliProvider {
		provider.AutoModels = cfg.formAutoModels != aiFormAutoModelsOff
	}
	connectionChanged := false
	resetAuth := false
	old, editing := store.Provider{}, false
	if cfg.editID == "" {
		provider.ID = newProviderID()
	} else if previous, ok := state.aiProviderByID(cfg.editID); ok {
		old, editing = previous, true
		provider.Enabled = old.Enabled
		if keepsKey {
			provider.APIKey, provider.HasKey = old.APIKey, old.HasKey
		}
		if !headersChanged {
			provider.Headers, provider.HasHeaderValues = old.Headers, old.HasHeaderValues
		}
		connectionChanged = provider.Kind != old.Kind || provider.BaseURL != old.BaseURL || provider.ModelsURL != old.ModelsURL ||
			provider.ProxyURL != old.ProxyURL || proxyPassword != "" || keyChanged || provider.AuthStyle != old.AuthStyle ||
			headersChanged ||
			provider.CLIPath != old.CLIPath
		resetAuth = cliProvider && (provider.Kind != old.Kind || provider.CLIPath != old.CLIPath)
	}
	if headersChanged && cfg.headersUnread && !state.aiKeepUnreadHeaderValues(old, headers) {
		cfg.formErr = m.HeaderValuesUnavailable
		return
	}
	// Only a deliberate header edit replaces the vault record. Removing all
	// rows clears it; saving other provider settings leaves it alone.
	var headerChanges []vault.Change
	if headersChanged {
		secret := aiHeaderValuesSecretName(provider.ID)
		if len(headers) == 0 {
			headerChanges = append(headerChanges, vault.Change{Name: secret, Delete: true})
		} else {
			encoded, err := json.Marshal(headers)
			if err != nil {
				cfg.formErr = fmt.Sprintf(m.ErrFormSaveFmt, err.Error())
				return
			}
			headerChanges = append(headerChanges, vault.Change{Name: secret, Value: string(encoded)})
		}
	}
	// The switch is stored only when the user moved it: saving an unrelated
	// edit from a window whose cache still holds the old value must not turn
	// discovery back on after another window turned it off.
	autoModelsChanged := !cliProvider && (!editing || provider.AutoModels != old.AutoModels)
	// A proxy password is a secret like the API key: the URL keeps only the
	// address and user name, and the password goes to the vault.
	var proxyChanges []vault.Change
	if proxyPassword != "" {
		provider.HasProxyPassword = true
		proxyChanges = append(proxyChanges, vault.Change{Name: aiProxyPasswordSecretName(provider.ID), Value: proxyPassword})
	} else if editing && proxyAddress == old.ProxyURL {
		provider.HasProxyPassword = old.HasProxyPassword
	} else if editing && old.HasProxyPassword {
		proxyChanges = append(proxyChanges, vault.Change{Name: aiProxyPasswordSecretName(provider.ID), Delete: true})
	}
	db, err := state.aiStore()
	if err == nil {
		var changes []vault.Change
		switch {
		case keyChanged && key != "":
			changes = append(changes, vault.Change{Name: aiKeySecretName(provider.ID), Value: key})
		case keyChanged:
			// The form showed the saved key and the user emptied it.
			changes = append(changes, vault.Change{Name: aiKeySecretName(provider.ID), Delete: true})
		}
		changes = append(changes, proxyChanges...)
		changes = append(changes, headerChanges...)
		commit := func() error {
			if connectionChanged {
				return db.UpdateProviderConnection(provider)
			}
			return db.SaveProvider(provider)
		}
		switch {
		case len(changes) == 0:
			err = commit()
		case state.secrets.vault == nil:
			err = errors.New(state.messages.VaultUnavailable)
		default:
			err = state.secrets.vault.ApplyWithCommit(changes, commit)
		}
		if err == nil && autoModelsChanged {
			// SaveProvider keeps auto_models for every caller, so the form's
			// choice is stored through the setter that owns the column.
			err = db.SetProviderAutoModels(provider.ID, provider.AutoModels)
		}
	}
	if err != nil {
		message := state.aiScrub(err.Error(), key)
		if proxyPassword != "" {
			message = strings.ReplaceAll(message, proxyPassword, "***")
		}
		// A header value is a secret like the key: keep it out of the message.
		for _, h := range headers {
			if h.Value != "" {
				message = strings.ReplaceAll(message, h.Value, "***")
			}
		}
		cfg.formErr = fmt.Sprintf(m.ErrFormSaveFmt, message)
		return
	}
	if cfg.editID == "" {
		state.aiInspectProvider(provider.ID)
	}
	if connectionChanged {
		if selected, ok := state.aiSelectedProvider(); ok {
			cfg.selected = selected.ID
			if selected.ID == provider.ID {
				state.cancelAIFetch()
				cfg.fetched, cfg.fetchErr, cfg.fetchUnsupported = false, "", false
			}
		}
		aiAutoRefreshAttempted.Delete(state.aiAutoRefreshKey(provider.ID))
	}
	if resetAuth {
		state.aiResetCLIAuth(provider.ID)
	}
	// Switching discovery off stops a fetch that is still running, so its
	// result cannot fill the catalog the user just closed.
	if !cliProvider && !provider.AutoModels && cfg.fetch != nil && cfg.fetch.providerID == provider.ID {
		state.cancelAIFetch()
		cfg.fetched, cfg.fetchErr, cfg.fetchUnsupported = false, "", false
	}
	state.aiCloseDialog()
	state.aiWrote()
	if selected, ok := state.aiSelectedProvider(); ok && selected.ID == provider.ID {
		// A connection edit cleared the refresh time while keeping the model rows.
		state.aiAutoFetchModels()
	}
}

// aiSaveKey puts a provider's API key into the vault.
func (state *State) aiSaveKey(providerID, key string) error {
	opened := state.secrets.vault
	if opened == nil {
		return errors.New(state.messages.VaultUnavailable)
	}
	if err := opened.Set(aiKeySecretName(providerID), key); err != nil {
		return errors.New(state.vaultErrorText(err))
	}
	return nil
}

// deleteSecretsUntilError deletes the named secrets in order and stops at the
// first failure, so that a later success cannot hide it.
func deleteSecretsUntilError(names []string, del func(string) error) error {
	for _, name := range names {
		if err := del(name); err != nil {
			return err
		}
	}
	return nil
}

func (state *State) aiDeleteProvider(id string) {
	if state.ai.login != nil && state.ai.login.provider.ID == id {
		state.aiStopCLILogin()
	}
	if check := state.ai.authChecks[id]; check != nil {
		check.cancel()
		delete(state.ai.authChecks, id)
	}
	cfg := &state.ai.cfg
	db, err := state.aiStore()
	if err == nil {
		// CLI providers have no API key or proxy password. Asking for the master
		// password just to delete one is both surprising and unnecessary.
		provider, hasProvider := state.aiProviderByID(id)
		if opened := state.secrets.vault; hasProvider && opened != nil {
			var names []string
			if provider.HasKey {
				names = append(names, aiKeySecretName(id))
			}
			if provider.HasProxyPassword {
				names = append(names, aiProxyPasswordSecretName(id))
			}
			if provider.HasHeaderValues {
				names = append(names, aiHeaderValuesSecretName(id))
			}
			// The secrets go first, so a failure leaves the provider whole. A
			// locked vault is opened and the deletion tried again.
			switch err = deleteSecretsUntilError(names, opened.Delete); {
			case errors.Is(err, vault.ErrNeedsConversion):
				state.openVaultUnlock(nil, func() { state.aiDeleteProvider(id) })
				return
			case err != nil:
				err = errors.New(state.vaultErrorText(err))
			}
		}
	}
	if err == nil {
		err = db.DeleteProvider(id)
	}
	if err != nil {
		cfg.notice = state.aiScrub(err.Error(), "")
		return
	}
	inspected, hasInspected := state.aiSelectedProvider()
	if cfg.fetch != nil && cfg.fetch.providerID == id {
		state.cancelAIFetch()
	}
	if cfg.probingProvider == id {
		state.aiCancelProbe()
	}
	if cfg.selected == id || (hasInspected && inspected.ID == id) {
		cfg.probeErrModel = ""
		cfg.selected, cfg.modelsExpanded, cfg.fetched, cfg.modelErr = "", false, false, ""
		cfg.modelInput = newModelInput()
		cfg.modelSearch, cfg.modelSearchLast = newModelSearch(), ""
		cfg.modelFilter = aiModelFilterAll
	}
	state.aiWrote()
}

// aiModelsOf counts the models of a provider and how many are enabled,
// excluding non-chat models.
func (state *State) aiModelsOf(providerID string) (total, enabled int) {
	provider, _ := state.aiProviderByID(providerID)
	selected := state.aiProviderModel(provider)
	for _, model := range state.ai.models {
		if model.ProviderID == providerID && state.aiOffersModel(providerID, model.Name) {
			total++
			if model.Enabled || model.Name == selected {
				enabled++
			}
		}
	}
	return total, enabled
}

// CLI selectors are opaque; HTTP name heuristics cannot classify custom routes.
func (state *State) aiOffersModel(providerID, name string) bool {
	provider, _ := state.aiProviderByID(providerID)
	return store.IsCLIKind(provider.Kind) || probe.IsChatOrReasoningModel(name)
}

// aiModelLabel names a model for display while its ID stays in Model.Name.
func (state *State) aiModelLabel(isCLI bool, model store.Model) string {
	if isCLI && model.Name == "default" {
		return state.messages.AISettings.CLIDefaultModel
	}
	if model.DisplayName != "" {
		return model.DisplayName
	}
	return model.Name
}

// aiModelMatchesQuery searches both the ID and the label.
func (state *State) aiModelMatchesQuery(isCLI bool, model store.Model, query string) bool {
	return query == "" || aiModelMatchesSearch(model.Name, state.aiModelLabel(isCLI, model), query)
}

// aiModelCounts reports the total and enabled model counts matching the search.
func (state *State) aiModelCounts(providerID string) (total, enabled int) {
	query := state.aiModelSearchQuery()
	provider, _ := state.aiProviderByID(providerID)
	isCLI, selected := store.IsCLIKind(provider.Kind), state.aiProviderModel(provider)
	for _, model := range state.ai.models {
		if model.ProviderID == providerID && state.aiOffersModel(providerID, model.Name) {
			if !state.aiModelMatchesQuery(isCLI, model, query) {
				continue
			}
			total++
			if model.Enabled || model.Name == selected {
				enabled++
			}
		}
	}
	return total, enabled
}

// aiAllChatModels returns all chat/reasoning models of a provider, ignoring UI filters.
func (state *State) aiAllChatModels(providerID string) []store.Model {
	var list []store.Model
	for _, model := range state.ai.models {
		if model.ProviderID == providerID && state.aiOffersModel(providerID, model.Name) {
			list = append(list, model)
		}
	}
	return list
}

// aiFilteredModels applies the current list filters and sort to one provider.
func (state *State) aiFilteredModels(providerID string) []store.Model {
	cfg := &state.ai.cfg

	provider, _ := state.aiProviderByID(providerID)
	isCLI, selected := store.IsCLIKind(provider.Kind), state.aiProviderModel(provider)
	query := state.aiModelSearchQuery()
	var filtered []store.Model
	for _, model := range state.ai.models {
		if model.ProviderID != providerID || (!isCLI && !probe.IsChatOrReasoningModel(model.Name)) {
			continue
		}
		switch cfg.modelFilter {
		case aiModelFilterEnabled:
			if !model.Enabled && model.Name != selected {
				continue
			}
		case aiModelFilterInUse:
			if model.Name != selected {
				continue
			}
		}
		if state.aiModelMatchesQuery(isCLI, model, query) {
			filtered = append(filtered, model)
		}
	}

	if cfg.modelSort != aiModelSortDefault {
		byLatency := cfg.modelSort == aiModelSortLatencyAsc || cfg.modelSort == aiModelSortLatencyDesc
		slices.SortStableFunc(filtered, func(a, b store.Model) int {
			if byLatency {
				left, leftOK := state.aiGetProbeResult(providerID, a.Name)
				right, rightOK := state.aiGetProbeResult(providerID, b.Name)
				leftOK = leftOK && left.Status == probe.StatusSuccess
				rightOK = rightOK && right.Status == probe.StatusSuccess

				// Successful probes rank first in either direction.
				switch {
				case leftOK && !rightOK:
					return -1
				case rightOK && !leftOK:
					return 1
				case leftOK && left.Latency != right.Latency:
					if cfg.modelSort == aiModelSortLatencyDesc {
						return cmp.Compare(right.Latency, left.Latency)
					}
					return cmp.Compare(left.Latency, right.Latency)
				}
			}
			return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		})
	}

	// Keep the CLI's own default option above the sorted results.
	if isCLI {
		for i, model := range filtered {
			if model.Name == "default" {
				copy(filtered[1:i+1], filtered[:i])
				filtered[0] = model
				break
			}
		}
	}

	return filtered
}

// aiModelAt is the nth model of a provider in the stored order.
func (state *State) aiModelAt(providerID string, n int) (store.Model, bool) {
	for _, model := range state.ai.models {
		if model.ProviderID != providerID {
			continue
		}
		if n == 0 {
			return model, true
		}
		n--
	}
	return store.Model{}, false
}

// aiModelOnRow returns the model at a visible row in the filtered list.
func (state *State) aiModelOnRow(row int) (store.Provider, store.Model, bool) {
	provider, ok := state.aiSelectedProvider()
	if !ok {
		return store.Provider{}, store.Model{}, false
	}
	filtered := state.aiFilteredModels(provider.ID)
	shown := len(filtered)
	if !state.ai.cfg.modelsExpanded {
		shown = min(shown, aiModelPreviewSize)
	}
	if row < 0 || row >= shown {
		return store.Provider{}, store.Model{}, false
	}
	return provider, filtered[row], true
}

// aiUseModel saves the selected row as the model in use for its provider.
func (state *State) aiUseModel(row int) {
	provider, model, ok := state.aiModelOnRow(row)
	if !ok {
		return
	}
	db, err := state.aiStore()
	if err == nil {
		err = db.SetProviderModel(provider.ID, model.Name)
	}
	if err != nil {
		state.ai.cfg.notice = state.aiScrub(err.Error(), provider.APIKey)
		return
	}
	state.aiWrote()
}

// aiDeleteModel removes one model row, whether it was added by hand or found
// by discovery, and records its name as an exclusion so a later catalog
// refresh does not bring it back. The model in use keeps its row, a probing
// model cannot be removed mid-flight, and a CLI provider keeps its built-in
// default option.
func (state *State) aiDeleteModel(row int) {
	provider, model, ok := state.aiModelOnRow(row)
	if !ok || state.aiIsDefault(provider.ID, model.Name) || state.aiIsProbing(provider.ID, model.Name) {
		return
	}
	if store.IsCLIKind(provider.Kind) && model.Name == "default" {
		return // the built-in CLI option has no other way back
	}
	db, err := state.aiStore()
	if err == nil {
		err = db.ExcludeModel(provider.ID, model.Name)
	}
	if err != nil {
		state.ai.cfg.notice = state.aiScrub(err.Error(), provider.APIKey)
		return
	}
	cfg := &state.ai.cfg
	if cfg.excludedFor == provider.ID && cfg.excluded != nil {
		cfg.excluded[model.Name] = true
	}
	delete(cfg.probeResults[provider.ID], model.Name)
	if cfg.probeErrModel == model.Name {
		cfg.probeErrModel = ""
	}
	state.aiWrote()
	// The summary line counts the discovered rows the list still shows, and
	// a failed fetch keeps its error rather than a fresh count.
	if cfg.fetched && cfg.fetchErr == "" && !cfg.fetchUnsupported {
		cfg.fetchCount = state.aiDiscoveredCount(provider.ID)
		if cfg.fetchCount == 0 {
			cfg.fetched = false
		}
	}
}

// aiDiscoveredCount counts the discovered rows a provider's list holds.
func (state *State) aiDiscoveredCount(providerID string) int {
	n := 0
	for _, model := range state.ai.models {
		if model.ProviderID == providerID && model.Discovered {
			n++
		}
	}
	return n
}

// aiClearModels empties one provider's model list after the confirmation:
// every row, exclusion and probe result goes, and a fetch or probe in flight
// is abandoned because its catalog or results would refill the list. The
// store stamps the refresh time, so the empty list stays until a manual
// refresh.
func (state *State) aiClearModels(providerID string) {
	cfg := &state.ai.cfg
	provider, ok := state.aiProviderByID(providerID)
	if !ok {
		return
	}
	db, err := state.aiStore()
	if err == nil {
		_, err = db.ClearModels(providerID)
	}
	if err != nil {
		cfg.notice = state.aiScrub(err.Error(), provider.APIKey)
		return
	}
	if cfg.fetch != nil && cfg.fetch.providerID == providerID {
		state.cancelAIFetch()
	}
	if cfg.probeCancel != nil && cfg.probingProvider == providerID {
		state.aiCancelProbe()
		cfg.probeSeq++ // fence off results of probes already in flight
	}
	// The fetch summary described a list that no longer exists.
	cfg.fetched, cfg.fetchCount = false, 0
	cfg.fetchErr, cfg.fetchUnsupported = "", false
	delete(cfg.probeResults, providerID)
	cfg.probeErrModel = ""
	if cfg.excludedFor == providerID {
		cfg.excluded, cfg.excludedFor = nil, ""
	}
	state.aiWrote()
}

func (state *State) aiToggleModel(row int) {
	provider, model, ok := state.aiModelOnRow(row)
	if !ok || state.aiIsDefault(provider.ID, model.Name) {
		return // the default model stays on
	}
	db, err := state.aiStore()
	if err == nil {
		err = db.SetModelEnabled(provider.ID, model.Name, !model.Enabled)
	}
	if err != nil {
		state.ai.cfg.notice = state.aiScrub(err.Error(), provider.APIKey)
		return
	}
	state.aiWrote()
}

func (state *State) aiSetGlobalDefaultModel(providerID, modelName string) {
	if !state.aiModelAvailable(providerID, modelName) {
		return
	}
	db, err := state.aiStore()
	if err == nil {
		err = db.SetDefaultModel(providerID, modelName)
	}
	if err != nil {
		provider, _ := state.aiProviderByID(providerID)
		state.ai.cfg.notice = state.aiScrub(err.Error(), provider.APIKey)
		return
	}
	state.aiWrote()
}

// aiIsDefault reports whether a model is the selection of its own provider.
func (state *State) aiIsDefault(providerID, model string) bool {
	provider, ok := state.aiProviderByID(providerID)
	return ok && model == state.aiProviderModel(provider)
}

// aiAddModel adds the name typed in the model field to the selected provider,
// for providers that do not list their models.
func (state *State) aiAddModel() {
	cfg := &state.ai.cfg
	provider, ok := state.aiSelectedProvider()
	name := strings.TrimSpace(cfg.modelInput.String())
	if !ok || name == "" {
		return
	}
	if len([]rune(name)) > 200 || strings.ContainsFunc(name, unicode.IsSpace) {
		cfg.modelErr = state.messages.AISettings.ErrModelName
		return
	}
	// The list shows the models that can chat, so a name it would hide cannot be
	// added either; otherwise the model would vanish the moment it was saved.
	if !state.aiOffersModel(provider.ID, name) {
		cfg.modelErr = state.messages.AISettings.ErrModelNotChat
		return
	}
	cfg.modelErr = ""
	db, err := state.aiStore()
	if err != nil {
		return
	}
	models := state.aiModelList(provider.ID)
	found := false
	for index := range models {
		if models[index].Name == name {
			models[index].Enabled, found = true, true
		}
	}
	if !found {
		models = append(models, store.Model{ProviderID: provider.ID, Name: name, Enabled: true, Manual: true})
	}
	sortModels(models)
	if err := db.SaveModels(provider.ID, models); err != nil {
		cfg.notice = state.aiScrub(err.Error(), provider.APIKey)
		return
	}
	// Adding a name by hand takes back an earlier exclusion of it.
	if err := db.UnexcludeModel(provider.ID, name); err != nil {
		cfg.notice = state.aiScrub(err.Error(), provider.APIKey)
		return
	}
	if cfg.excluded != nil && cfg.excludedFor == provider.ID {
		delete(cfg.excluded, name)
	}
	if active, _ := state.aiDefaultModel(); active == "" && state.ai.settings.defaultProvider == "" {
		if err := db.SetDefaultModel(provider.ID, name); err != nil {
			cfg.notice = state.aiScrub(err.Error(), provider.APIKey)
		}
	}
	cfg.modelInput = newModelInput()
	if query := state.aiModelSearchQuery(); query != "" && !aiModelMatchesSearch(name, "", query) {
		cfg.modelSearch = newModelSearch()
		cfg.modelSearchLast = ""
		cfg.modelsExpanded = false
	}
	state.aiWrote()
}

func sortModels(models []store.Model) {
	sort.Slice(models, func(i, j int) bool { return models[i].Name < models[j].Name })
}

// aiModelList copies the models of a provider.
func (state *State) aiModelList(providerID string) []store.Model {
	var list []store.Model
	for _, model := range state.ai.models {
		if model.ProviderID == providerID {
			list = append(list, model)
		}
	}
	return list
}

// aiFetchModels asks the selected provider which models it offers, off the
// window thread. A second press while it runs cancels it. A provider with
// discovery off keeps whatever list it holds, so the button stays out.
func (state *State) aiFetchModels() {
	cfg := &state.ai.cfg
	if cfg.fetch != nil {
		state.cancelAIFetch()
		return
	}
	provider, ok := state.aiSelectedProvider()
	if !ok || !provider.AutoModels {
		return
	}
	provider, ready := state.aiKeyedProvider(provider, state.aiFetchModels)
	if !ready {
		return
	}
	state.aiStartModelFetch(provider)
}

// aiStartModelFetch starts discovery with the credentials already resolved and
// reports whether a request left. The stored discovery switch and catalog
// revision are read together here, before the request is dispatched: another
// window may have turned discovery off after this one cached the provider, and
// a clear or connection edit made while the request runs outranks its result.
// Either way no request goes out for a provider whose stored switch is off.
func (state *State) aiStartModelFetch(provider store.Provider) bool {
	cfg := &state.ai.cfg
	key := provider.APIKey
	db, derr := state.aiStore()
	var fence store.DiscoveryFence
	if derr == nil {
		fence, derr = db.DiscoveryFence(provider.ID)
	}
	if derr != nil {
		// Without the stored switch and revision the result could not be
		// fenced, so the request is not started and the failure is shown.
		cfg.fetched, cfg.fetchErr = true, state.aiScrub(derr.Error(), key)
		return false
	}
	if !fence.On {
		// Discovery is off in the store — turned off here, or in another
		// window whose write this one has not read back. The provider is not
		// contacted and the page follows the stored choice.
		state.aiAdoptDiscoveryOff(provider.ID)
		return false
	}
	client := state.aiProvider(provider)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	fetch := &aiFetch{providerID: provider.ID, cancel: cancel, revision: fence.Revision}
	cfg.probeErrModel = ""
	cfg.fetch, cfg.fetched, cfg.fetchErr, cfg.modelErr = fetch, false, "", ""
	cfg.fetchUnsupported = false
	go func() {
		models, err := client.Models(ctx)
		state.aiPost(func(s *State) { s.aiFetchDone(fetch, models, err, key) })
	}()
	return true
}

// aiAdoptDiscoveryOff makes this window follow a discovery switch another
// window turned off: the cached provider takes the stored choice, so the
// refresh button and the empty-catalog text match it, and an open provider
// form no longer offers to save the switch back on. A fetch already running
// here is not touched: its result is refused by the store's fence, which then
// reads the stored state back.
func (state *State) aiAdoptDiscoveryOff(providerID string) {
	cfg := &state.ai.cfg
	for index := range state.ai.providers {
		if state.ai.providers[index].ID == providerID {
			state.ai.providers[index].AutoModels = false
		}
	}
	if cfg.dialog == aiDialogProvider && cfg.editID == providerID {
		cfg.formAutoModels = aiFormAutoModelsOff
	}
}

// cancelAIFetch abandons a fetch in progress.
func (state *State) cancelAIFetch() {
	cfg := &state.ai.cfg
	if cfg.fetch != nil {
		cfg.fetch.cancel()
		cfg.fetch = nil
	}
}

// aiFenceDropped reports whether a catalog write was refused because the state
// it depended on changed while the request ran: discovery was turned off, the
// catalog was cleared or the connection was edited (in another window, which
// does not share this one's cache), or the provider was removed.
func aiFenceDropped(err error) bool {
	return errors.Is(err, store.ErrDiscoveryOff) || errors.Is(err, store.ErrCatalogSuperseded) ||
		errors.Is(err, store.ErrNotFound)
}

// aiFetchDone merges the fetched catalog with the user's existing model choices.
func (state *State) aiFetchDone(fetch *aiFetch, models []llm.ModelInfo, err error, key string) {
	cfg := &state.ai.cfg
	if cfg.fetch != fetch {
		return // cancelled or superseded
	}
	cfg.fetch = nil
	fetch.cancel()
	provider, ok := state.aiProviderByID(fetch.providerID)
	if !ok {
		return
	}
	// Discovery off means the catalog the fetch found is no longer wanted:
	// a switch turned off while the request ran discards its result.
	if !provider.AutoModels {
		return
	}
	codex := provider.Kind == store.KindCodexCLI
	cliProvider := store.IsCLIKind(provider.Kind)
	activeProvider, _ := state.aiDefaultModel()
	cfg.fetchUnsupported = cliProvider && errors.Is(err, cli.ErrModelsUnsupported)
	if err != nil && !cfg.fetchUnsupported {
		cfg.fetched, cfg.fetchErr = true, state.aiScrub(err.Error(), key)
		if codex && errors.Is(err, cli.ErrModelDiscovery) {
			cfg.fetchErr = state.messages.AISettings.CodexModelsUnavailable
		}
		if !codex || len(models) == 0 || errors.Is(err, context.Canceled) {
			return
		}
	}

	db, derr := state.aiStore()
	if derr != nil {
		cfg.fetched, cfg.fetchErr = true, state.aiScrub(derr.Error(), key)
		return
	}
	var refreshedAt time.Time
	if err == nil {
		refreshedAt = state.wallNow()
	}
	selected := state.aiProviderModel(provider)
	// The merge runs inside the write transaction against the rows, exclusions
	// and selection as they are stored at that moment, so an edit made while
	// the request ran — a switch flipped, a model added or removed, another
	// model selected, here or in another window — is merged with rather than
	// overwritten. What fences the result off is discovery turned off, a
	// clear and a change of the connection, which the transaction checks too.
	var merged []store.Model
	defaultFound := false
	merged, derr = db.SaveDiscoveredCatalog(fetch.providerID, fetch.revision, refreshedAt, func(stored store.DiscoveredCatalog) []store.Model {
		byName := make(map[string]store.Model, len(stored.Rows))
		for _, old := range stored.Rows {
			byName[old.Name] = old
		}
		seen := make(map[string]bool, len(models))
		var out []store.Model
		for _, info := range models {
			name := strings.TrimSpace(info.ID)
			// Names the user removed stay removed: the catalog refresh skips
			// them, so a deleted discovered row does not come back.
			if name == "" || seen[name] || stored.Excluded[name] || (!cliProvider && !probe.IsChatOrReasoningModel(name)) {
				continue
			}
			seen[name] = true
			if name == "default" {
				defaultFound = true
			}
			model := store.Model{
				ProviderID: fetch.providerID, Name: name, DisplayName: info.DisplayName,
				Enabled: cliProvider, Discovered: !cliProvider || name != "default",
			}
			if old, ok := byName[name]; ok {
				model.Enabled, model.Discovered, model.Manual = old.Enabled, old.Discovered, old.Manual
			}
			out = append(out, model)
			if len(out) >= 2000 {
				break
			}
		}
		// The first refresh of a provider that holds no rows switches its
		// first listed model on, so the list has one usable entry. Applied
		// after sorting so it is the same row "first" selects below.
		enableFirst := len(out) > 0 && !cliProvider && len(stored.Rows) == 0
		// Keep manual entries, entries of unknown origin, and the selected
		// model. Drop stale CLI discoveries only after a complete refresh,
		// preserving conversation picks.
		for _, old := range stored.Rows {
			pinned := state.ai.modelPinned && state.ai.modelProvider == old.ProviderID && state.ai.modelName == old.Name
			keep := old.Manual || !old.Discovered || old.Name == stored.Selected || old.Name == selected ||
				(cliProvider && (err != nil || pinned)) ||
				(!cliProvider && old.Enabled)
			// An excluded name a stale row brought back (a sync record or
			// another window's list) stays out: the exclusion wins over the row.
			if old.Discovered && stored.Excluded[old.Name] {
				keep = false
			}
			if !seen[old.Name] && keep {
				out = append(out, old)
			}
		}
		sortModels(out)
		if enableFirst && len(out) > 0 {
			out[0].Enabled = true
		}
		return out
	})
	if aiFenceDropped(derr) {
		// The stored choice outranks this result: nothing is written, no
		// summary describes rows that are not there, and the stored state is
		// read back so the list shows what actually holds now.
		cfg.fetched, cfg.fetchCount = false, 0
		cfg.fetchErr, cfg.fetchUnsupported = "", false
		state.reloadAI()
		return
	}
	if derr != nil {
		cfg.fetched, cfg.fetchErr = true, state.aiScrub(derr.Error(), key)
		return
	}
	first := ""
	if len(merged) > 0 {
		first = merged[0].Name
	}
	if cliProvider && defaultFound {
		first = "default"
	}
	if activeProvider == "" && state.ai.settings.defaultProvider == "" && first != "" {
		derr = db.SetDefaultModel(fetch.providerID, first)
	}
	if derr != nil {
		cfg.fetched, cfg.fetchErr = true, state.aiScrub(derr.Error(), key)
		return
	}
	// The summary counts the discovered rows the catalog now holds — the
	// delete path recomputes the same way — so a CLI provider's built-in
	// default option and rows the user added by hand are not part of it.
	count := 0
	for _, model := range merged {
		if model.Discovered {
			count++
		}
	}
	cfg.fetched, cfg.fetchCount = true, count
	state.aiWrote()
}

// aiClearHistory deletes every saved conversation and starts the panel afresh.
func (state *State) aiClearHistory() {
	if state.ai.anyBusy() {
		return
	}
	state.settleGroupAIHistory()
	cfg := &state.ai.cfg
	db, err := state.aiStore()
	if err == nil {
		err = db.DeleteAllConversations()
	}
	if err != nil {
		cfg.notice = state.aiScrub(err.Error(), "")
		return
	}
	state.ai.conversations = nil
	state.ai.background = slices.DeleteFunc(state.ai.background, func(c *aiConversation) bool {
		if !c.hasDraft() {
			return true
		}
		c.discardTranscript()
		return false
	})
	state.aiDiscardTranscript()
	cfg.clearedDone = true
	state.aiSettingsChanged()
}

const aiMCPClientFormat = "claude mcp add --transport http motty %s --header \"Authorization: Bearer %s\""

// aiMCPURL is the address local desktop clients connect to.
func (state *State) aiMCPURL() string {
	if browserPlatform() {
		if state.ai.mcpToken == "" {
			return ""
		}
		return webMCPOrigin() + mcp.Path
	}
	if state.ai.mcpAddr == "" {
		return ""
	}
	return "http://" + state.ai.mcpAddr + mcp.Path
}

// aiMCPRemoteURL is the non-loopback address shown separately for remote named
// clients when listening beyond loopback.
func (state *State) aiMCPRemoteURL() string {
	if state.ai.mcpRemoteAddr == "" {
		return ""
	}
	return "http://" + state.ai.mcpRemoteAddr + mcp.Path
}

func (state *State) aiMCPReady() bool {
	return state.ai.settings.mcpEnabled && (browserPlatform() || state.ai.mcpAddr != "" || state.ai.mcpRemoteAddr != "") && state.ai.mcpToken != ""
}

// aiMCPLocalReady reports whether a loopback endpoint is available for local
// desktop master-token clients. Explicit non-loopback single-NIC binds run
// without a loopback endpoint and cannot accept the master token.
func (state *State) aiMCPLocalReady() bool {
	return state.aiMCPReady() && (browserPlatform() || state.ai.mcpAddr != "")
}

func (state *State) aiCopyMCP(target gfx.ID, value string) {
	if !state.aiMCPReady() {
		return
	}
	state.aiCopyText(target, value)
}

// ── Model Probing ──

func (state *State) aiGetProbeResult(providerID, modelName string) (probe.Result, bool) {
	cfg := &state.ai.cfg
	if cfg.probeResults == nil {
		return probe.Result{}, false
	}
	pm, ok := cfg.probeResults[providerID]
	if !ok {
		return probe.Result{}, false
	}
	res, ok := pm[modelName]
	return res, ok
}

func (state *State) aiSetProbeResult(providerID, modelName string, res probe.Result) {
	cfg := &state.ai.cfg
	if cfg.probeResults == nil {
		cfg.probeResults = make(map[string]map[string]probe.Result)
	}
	pm, ok := cfg.probeResults[providerID]
	if !ok {
		pm = make(map[string]probe.Result)
		cfg.probeResults[providerID] = pm
	}
	pm[modelName] = res
	if providerID != "" && providerID == state.aiInspectedProviderID() {
		if res.Status == probe.StatusFailed && cfg.probingModel == modelName && res.Error != "" {
			cfg.probeErrModel = modelName
		} else if cfg.probeErrModel == modelName && (res.Status == probe.StatusRunning || res.Status == probe.StatusSuccess) {
			cfg.probeErrModel = ""
		}
	}
}

func (state *State) aiIsProbing(providerID, modelName string) bool {
	cfg := &state.ai.cfg
	if cfg.probeCancel == nil || cfg.probingProvider != providerID {
		return false
	}
	if cfg.probingModel != "" {
		return cfg.probingModel == modelName
	}
	res, ok := state.aiGetProbeResult(providerID, modelName)
	return ok && res.Status == probe.StatusRunning
}

func (state *State) aiCancelProbe() {
	cfg := &state.ai.cfg
	if cfg.probeCancel != nil {
		cfg.probeCancel()
		cfg.probeCancel = nil
		cfg.probingProvider = ""
		cfg.probingModel = ""
		cfg.probeProgress = [2]int{0, 0}
	}
}

// aiProbeConcurrency returns the dialog's choice or the provider's default.
func (state *State) aiProbeConcurrency() int {
	if concurrency := state.ai.cfg.probeConcurrency; concurrency > 0 {
		return concurrency
	}
	if provider, ok := state.aiSelectedProvider(); ok && store.IsCLIKind(provider.Kind) {
		return 1
	}
	return 4
}

func (state *State) aiProbeTimeout() time.Duration {
	if state.ai.cfg.probeTimeout <= 0 {
		return probe.DefaultTimeout
	}
	return state.ai.cfg.probeTimeout
}

// aiProbeSingleModel tests the model selected by the row's latency button.
func (state *State) aiProbeSingleModel(row int) {
	provider, model, ok := state.aiModelOnRow(row)
	if !ok {
		return
	}
	cfg := &state.ai.cfg
	if cfg.probeCancel != nil {
		state.aiCancelProbe()
	}
	provider, ready := state.aiKeyedProvider(provider, func() { state.aiProbeSingleModel(row) })
	if !ready {
		return
	}
	client := state.aiProvider(provider)
	ctx, cancel := context.WithCancel(context.Background())
	cfg.probeCancel = cancel
	cfg.probingProvider = provider.ID
	cfg.probingModel = model.Name
	cfg.probeSeq++
	seq := cfg.probeSeq
	timeout := state.aiProbeTimeout()
	state.aiSetProbeResult(provider.ID, model.Name, probe.Result{Status: probe.StatusRunning, Timestamp: time.Now()})
	state.aiSettingsChanged()

	go func() {
		res := probe.ProbeModel(ctx, provider, model.Name, client, timeout)
		state.aiPost(func(s *State) {
			if s.ai.cfg.probeSeq != seq {
				return
			}
			s.aiSetProbeResult(provider.ID, model.Name, res)
			if s.ai.cfg.probeCancel != nil && s.ai.cfg.probingModel == model.Name {
				s.ai.cfg.probeCancel = nil
				s.ai.cfg.probingProvider = ""
				s.ai.cfg.probingModel = ""
			}
			s.aiSettingsChanged()
		})
	}()
}

// aiProbeAllModels probes every model of the selected provider.
func (state *State) aiProbeAllModels() {
	cfg := &state.ai.cfg
	if cfg.probeCancel != nil {
		state.aiCancelProbe()
		state.aiSettingsChanged()
		return
	}
	provider, ok := state.aiSelectedProvider()
	if !ok {
		return
	}
	provider, ready := state.aiKeyedProvider(provider, state.aiProbeAllModels)
	if !ready {
		return
	}
	models := state.aiAllChatModels(provider.ID)
	if len(models) == 0 {
		return
	}
	client := state.aiProvider(provider)
	ctx, cancel := context.WithCancel(context.Background())
	cfg.probeCancel = cancel
	cfg.probingProvider = provider.ID
	cfg.probingModel = ""
	cfg.probeSeq++
	seq := cfg.probeSeq
	cfg.probeProgress = [2]int{0, len(models)}
	timeout := state.aiProbeTimeout()
	concurrency := state.aiProbeConcurrency()

	for _, m := range models {
		state.aiSetProbeResult(provider.ID, m.Name, probe.Result{Status: probe.StatusRunning, Timestamp: time.Now()})
	}
	state.aiSettingsChanged()

	go func() {
		type job struct {
			model store.Model
		}
		jobs := make(chan job, len(models))
		for _, m := range models {
			jobs <- job{model: m}
		}
		close(jobs)

		workerCount := min(concurrency, len(models))
		doneCh := make(chan struct{}, len(models))

		for w := 0; w < workerCount; w++ {
			go func() {
				for j := range jobs {
					if ctx.Err() != nil {
						doneCh <- struct{}{}
						continue
					}
					res := probe.ProbeModel(ctx, provider, j.model.Name, client, timeout)
					state.aiPost(func(s *State) {
						if s.ai.cfg.probeSeq != seq {
							return
						}
						s.aiSetProbeResult(provider.ID, j.model.Name, res)
						s.ai.cfg.probeProgress[0]++
						s.aiSettingsChanged()
					})
					doneCh <- struct{}{}
				}
			}()
		}

		for i := 0; i < len(models); i++ {
			<-doneCh
		}

		state.aiPost(func(s *State) {
			if s.ai.cfg.probeSeq != seq {
				return
			}
			if s.ai.cfg.probeCancel != nil && s.ai.cfg.probingModel == "" {
				s.ai.cfg.probeCancel = nil
				s.ai.cfg.probingProvider = ""
			}

			s.aiSettingsChanged()
		})
	}()
}

// aiReasoningPresetConfigs are the manual effort ranges a model can offer.
var aiReasoningPresetConfigs = [...]store.ReasoningConfig{
	{Levels: []string{reasoning.LevelLow, reasoning.LevelMedium, reasoning.LevelHigh}, Default: reasoning.LevelMedium},
	{Levels: []string{reasoning.LevelMinimal, reasoning.LevelLow, reasoning.LevelMedium, reasoning.LevelHigh, reasoning.LevelXHigh, reasoning.LevelMax}, Default: reasoning.LevelMedium},
	{Levels: []string{reasoning.LevelDefault, reasoning.LevelHigh}, Default: reasoning.LevelHigh},
}

// aiReasoningPresetIndex finds the preset matching a saved manual level set.
func aiReasoningPresetIndex(levels []string) int {
	for i := range aiReasoningPresetConfigs {
		if slices.Equal(aiReasoningPresetConfigs[i].Levels, levels) {
			return i
		}
	}
	switch len(levels) {
	case 6:
		return 1
	case 2:
		return 2
	}
	return 0
}

// aiAutoReasoningDefault resolves the default effort of an auto-detected model:
// the user's override when it is one of the inferred levels, else the inferred default.
func aiAutoReasoningDefault(inferred *store.ReasoningConfig, override string) string {
	if override != "" && slices.Contains(inferred.Levels, override) {
		return override
	}
	return inferred.Default
}

// aiOpenModelReasoning 打开指定行模型的思考/推理努力配置对话框。
func (state *State) aiOpenModelReasoning(row int) {
	provider, model, ok := state.aiModelOnRow(row)
	if !ok {
		return
	}
	cfg := &state.ai.cfg
	cfg.reasoningProviderID = provider.ID
	cfg.reasoningModelName = model.Name
	cfg.reasoningDefault = ""
	cfg.reasoningAutoDefault = model.ReasoningDefaultOverride

	if model.ReasoningDisabled {
		cfg.reasoningMode = 2 // Disabled
		cfg.reasoningPreset = 0
	} else if model.Reasoning != nil && len(model.Reasoning.Levels) > 0 {
		cfg.reasoningMode = 1 // Enabled
		cfg.reasoningPreset = aiReasoningPresetIndex(model.Reasoning.Levels)
		preset := &aiReasoningPresetConfigs[cfg.reasoningPreset]
		cfg.reasoningDefault = model.Reasoning.Default
		if !slices.Contains(preset.Levels, cfg.reasoningDefault) {
			cfg.reasoningDefault = preset.Default
		}
	} else {
		cfg.reasoningMode = 0 // Auto
		cfg.reasoningPreset = 0
		if inferred := reasoning.InferReasoning(model.Name); inferred != nil && len(inferred.Levels) > 0 {
			cfg.reasoningDefault = aiAutoReasoningDefault(inferred, model.ReasoningDefaultOverride)
		}
	}
	cfg.dialog = aiDialogModelReasoning
}

// aiSaveModelReasoning 保存当前模型的思考配置至数据库并重载状态。
func (state *State) aiSaveModelReasoning() {
	cfg := &state.ai.cfg
	if cfg.reasoningProviderID == "" || cfg.reasoningModelName == "" {
		state.aiCloseDialog()
		return
	}
	var (
		reasoningCfg *store.ReasoningConfig
		autoDefault  string
		disabled     bool
	)
	switch cfg.reasoningMode {
	case 0: // Auto (清除覆写，恢复代际与命名自动推断)
		reasoningCfg = nil
		disabled = false
		if inferred := reasoning.InferReasoning(cfg.reasoningModelName); inferred != nil && len(inferred.Levels) > 0 &&
			cfg.reasoningDefault != "" && cfg.reasoningDefault != inferred.Default && slices.Contains(inferred.Levels, cfg.reasoningDefault) {
			autoDefault = cfg.reasoningDefault
		}
	case 1: // Enabled (手动强制开启)
		disabled = false
		presetIdx := cfg.reasoningPreset
		if presetIdx < 0 || presetIdx >= len(aiReasoningPresetConfigs) {
			presetIdx = 0
		}
		preset := &aiReasoningPresetConfigs[presetIdx]
		def := cfg.reasoningDefault
		if !slices.Contains(preset.Levels, def) {
			def = preset.Default
		}
		reasoningCfg = &store.ReasoningConfig{Levels: preset.Levels, Default: def}
	case 2: // Disabled (强制禁用)
		reasoningCfg = nil
		disabled = true
	}

	db, err := state.aiStore()
	if err == nil {
		err = db.SetModelReasoning(cfg.reasoningProviderID, cfg.reasoningModelName, reasoningCfg, autoDefault, disabled)
	}
	if err != nil {
		cfg.formErr = err.Error()
		return
	}
	state.aiWrote()
	state.aiCloseDialog()
}
