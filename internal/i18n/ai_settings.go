package i18n

// AISettingsMessages are the texts of the assistant's settings section.
type AISettingsMessages struct {
	AIDefaultModelGroup    string
	AIDefaultModelRow      string
	AIDefaultModelNone     string
	AIDefaultModelSearchPH string

	Title       string
	Description string
	// StoreErrorFmt takes the reason the assistant's database could not be used.
	StoreErrorFmt string

	// Providers.
	ProvidersTitle     string
	ProvidersEmpty     string
	ProviderAdd        string
	ProviderImport     string
	ProviderEdit       string
	ProviderDelete     string
	ProviderEnabled    string // accessible name of a provider's switch
	ProviderUse        string
	ProviderInUse      string
	ProviderKeySaved   string
	ProviderNoKey      string
	ProviderOfficial   string // shown for a provider that uses its official endpoint
	ProviderKindOpenAI string
	ProviderKindClaude string
	ProviderAuthAPIKey string
	ProviderAuthBearer string
	// ProviderFormatResponses is shown in the provider row of an OpenAI-compatible
	// provider that uses the Responses API. Chat Completions, the default, is not
	// named there.
	ProviderFormatResponses string

	// The provider dialog.
	FormAddTitle        string
	FormEditTitle       string
	FormDescription     string
	FormName            string
	FormNamePH          string
	FormKind            string
	FormAuth            string
	FormAuthAPIKey      string
	FormAuthBearer      string
	FormFormat          string
	FormFormatChat      string
	FormFormatResponses string
	// The route each protocol is sent to, shown under the choice.
	FormFormatChatRoute      string
	FormFormatResponsesRoute string
	FormPreset               string
	FormPresetCustom         string
	FormBaseURL              string
	FormBaseURLOpenAI        string // placeholder: the official default
	FormBaseURLClaude        string
	FormModelsURL            string
	FormModelsURLPH          string
	FormProxy                string
	FormProxyPH              string
	FormProxyHelp            string
	FormProxySaved           string
	FormAutoModels           string
	FormAutoModelsOn         string
	FormAutoModelsOff        string
	FormAutoModelsHelp       string
	// The provider's extra request headers: one name-and-value pair per row,
	// the buttons that add and remove a row, and the note and error the form
	// shows about them.
	FormHeader              string
	FormHeaderPH            string
	FormHeaderValue         string
	FormHeaderValuePH       string
	FormHeaderHelp          string
	FormHeaderAdd           string
	FormHeaderRemove        string
	ErrFormHeader           string
	HeaderValuesUnavailable string

	FormKey                string
	FormKeyPH              string
	FormKeySaved           string
	FormSave               string
	FormAdd                string
	ErrFormName            string
	ErrFormBaseURL         string
	ErrFormModelsURL       string
	ErrFormProxyURL        string
	ErrFormKey             string
	ErrFormSaveFmt         string
	ErrModelName           string
	ErrModelNotChat        string
	CLIPath                string
	CLIPathDefault         string
	CLIPathDetected        string
	CLIPathNotFound        string
	CLIFormDescription     string
	CLIDefaultModel        string
	CLIModelsNote          string
	CLIModelsUnsupported   string
	CLIModelsFetchedFmt    string
	CLIErrModels           string
	CodexModelsUnavailable string

	CLIAuthTitle            string
	CLIAuthLogin            string
	CLIAuthDevice           string
	CLIAuthRecheck          string
	CLIAuthUnknown          string
	CLIAuthSignedOut        string
	CLIAuthConfigured       string
	CLIAuthChecking         string
	CLIAuthSigningIn        string
	CLIAuthFailed           string
	CLIAuthCanceled         string
	CLIAuthCanceledCleared  string
	CLIAuthReplaceTitle     string
	CLIAuthReplaceBody      string
	CLIAuthReplaceConfirm   string
	CLIAuthTimeout          string
	CLIAuthSensitive        string
	CLIErrInstall           string
	CLIErrVersion           string
	CLIErrLogin             string
	CLIErrRunFmt            string
	CLIErrStartTimeout      string
	CLIErrMCPStart          string
	CLIErrImagesUnsupported string

	CLIErrCompatibilityFmt string
	CLIErrCheckUnavailable string
	CLIErrCheckInvalid     string
	CLIErrCapabilityFmt    string
	CLIErrIsolationFmt     string
	CLIVersionUnknown      string

	// Importing from magpie and cc-switch.
	ImportSourcesTitle              string
	ImportSourcesDesc               string
	ImportChooseTitle               string
	ImportChooseFile                string
	ImportChooseFromFile            string
	ImportChooseFileHint            string
	ImportPreview                   string
	ImportSourceMissing             string
	ImportSourceErrorFmt            string
	ImportSourceCountFmt            string
	ImportNoSources                 string
	ImportFileFailedFmt             string
	ImportPreviewTitle              string
	ImportPreviewDesc               string
	ImportSelectedFmt               string
	ImportUnavailableFmt            string
	ImportNoCandidates              string
	ImportBack                      string
	ImportApply                     string
	ImportGatewaySource             string
	ImportGatewayNote               string
	ImportModelsFmt                 string
	ImportReasonDisabled            string
	ImportReasonNoEndpoint          string
	ImportReasonUnsupportedProtocol string
	ImportReasonResponses           string
	ImportReasonOAuth               string
	ImportReasonGemini              string
	ImportReasonProxy               string
	ImportReasonUnsupportedApp      string
	ImportReasonAmbiguous           string
	ImportReasonNoChat              string
	ImportReasonUnsupportedAuth     string
	ImportReasonMalformed           string
	ImportReasonCountFmt            string
	ImportDoneTitle                 string
	ImportSummaryFmt                string
	ImportKeyFailedFmt              string
	ImportFailedFmt                 string
	ImportGatewayImported           string
	ImportClose                     string

	// Deleting a provider.
	DeleteTitle   string
	DeleteBodyFmt string
	DeleteConfirm string

	// Models.
	ModelsTitle            string
	ModelsNoProvider       string
	ModelsOfFmt            string
	ModelsDescFmt          string
	ModelsDescRefreshedFmt string
	ModelsRefresh          string
	ModelsFetching         string
	ModelsCancel           string
	ModelsFetchedFmt       string
	ModelsFailedFmt        string
	ModelsEmpty            string
	ModelDefault           string
	ModelUse               string
	ModelDelete            string
	// ModelDeleteManualOnly is kept for upstream's manual-delete path; the
	// discovery toggle makes discovered rows deletable, so #4040 no longer
	// shows it, but the catalogs still fill it for consistency.
	ModelDeleteManualOnly string
	ModelDeleteInUse      string
	ModelDeleteCLIDefault string
	ModelEnabled          string // accessible name of a model's switch
	ModelAddPH            string
	ModelAdd              string
	ModelExpandAll        string
	ModelCollapse         string
	ModelSearchPH         string
	ModelsSearchEmpty     string
	ModelsFetchOffTip     string // why the refresh button is disabled
	ModelsEmptyManual     string // empty list while discovery is off
	ModelsClearAll        string // button emptying the provider's model list

	// Model filtering and sorting
	ModelFilterAll       string
	ModelFilterEnabled   string
	ModelSortLabel       string
	ModelSortDefault     string
	ModelSortLatencyAsc  string
	ModelSortLatencyDesc string
	ModelSortNameAsc     string

	// Probing.
	ModelsProbeAll    string
	ModelsProbeTip    string
	ModelsProbeCancel string
	ProbeDialogTitle  string
	ProbeDialogDesc   string
	ProbeStartAction  string
	ModelsProbingFmt  string
	ProbeConcurrency  string
	ProbeTimeout      string
	ModelProbe        string
	ModelProbeTip     string
	ModelProbing      string
	ModelProbeSkipped string
	ProbeTimedOut     string
	ModelProbeFailed  string
	ModelTagReasoning string

	// Model Reasoning configuration dialog
	ModelReasoningTitle       string
	ModelReasoningDesc        string
	ModelReasoningMode        string
	ModelReasoningAuto        string
	ModelReasoningAutoDesc    string
	ModelReasoningEnable      string
	ModelReasoningEnableDesc  string
	ModelReasoningDisable     string
	ModelReasoningDisableDesc string
	ModelReasoningPreset      string
	ModelReasoningDefault     string
	ModelReasoningPresetDesc0 string
	ModelReasoningPresetDesc1 string
	ModelReasoningPresetDesc2 string
	ModelReasoningPreset3     string
	ModelReasoningPreset6     string
	ModelReasoningPreset2     string
	ModelReasoningSave        string
	ModelReasoningTagAuto     string
	ModelReasoningTagManual   string
	ModelReasoningTagOff      string

	// Behaviour.
	Instructions        string
	InstructionsDesc    string
	InstructionsPH      string
	BehaviourTitle      string
	AutoRun             string
	AutoRunDesc         string
	RiskLow             string
	RiskMedium          string
	RiskHigh            string
	MaxSteps            string
	TargetLimit         string
	ContextLines        string
	ContextOffHint      string
	ContextOff          string
	AttachmentTextLimit string
	SendKey             string
	Redact              string
	History             string
	ClearHistory        string
	ClearHistoryDesc    string
	ClearHistoryDone    string
	ClearHistoryBusy    string
	ClearTitle          string
	ClearBody           string
	ClearConfirm        string
	ClearModelsTitle    string
	ClearModelsBodyFmt  string
	ClearModelsConfirm  string

	// External access.
	MCPEnable          string
	MCPHTTPTitle       string
	MCPHTTPDescription string
	MCPEnableDesc      string

	MCPHostTerminals     string
	MCPHostToolsOn       string
	MCPHostToolsNoHosts  string
	MCPHostToolsNeedFull string

	// The page's sections, in the order a reader sets external access up.
	MCPSecConnect               string
	MCPSecConnectVia            string
	MCPSecPermissions           string
	MCPSecScope                 string
	MCPSecService               string
	MCPSecActivity              string
	MCPRunningFmt               string
	MCPViaHTTPShort             string
	MCPViaStdioShort            string
	AgentModeAllowAll           string
	MCPListenHost               string
	MCPListenHostInvalidRow     string
	MCPListenHostWarning        string
	MCPListenHostRemoteURLFmt   string
	MCPListenHostSpecificIPNote string
	MCPPortInvalidRow           string
	MCPPort                     string
	MCPPortAutomatic            string
	MCPPortInvalid              string
	MCPListenFailedFmt          string
	MCPMode                     string
	MCPModeDesc                 string
	MCPBlocklist                string
	MCPBlocklistDesc            string
	MCPBlocklistInvalid         string
	MCPHostToolsSudoOnly        string
	MCPQuietApproval            string
	MCPQuietApprovalDesc        string
	MCPApprovalWaiting          string
	MCPApprovalWaitingBody      string
	MCPModeObserve              string
	MCPModeAsk                  string
	MCPEndpoint                 string
	MCPNotRunning               string
	MCPOff                      string
	MCPCommand                  string
	MCPCopy                     string
	MCPCopyEntry                string
	MCPEntryHintFmt             string
	MCPCopied                   string
	MCPCopyFailed               string
	MCPToken                    string
	MCPTokenDesc                string
	MCPReset                    string
	MCPResetDone                string
	MCPConfig                   string
	MCPCopyURL                  string
	MCPCopyToken                string
	MCPAntigravityHint          string
	MCPClaudeHint               string
	MCPCursorHint               string
	MCPCodexHint                string
	MCPCherryHint               string
	MCPCodeBuddyHint            string
	MCPDeepSeekHint             string
	MCPOpenCodeHint             string
	MCPPiHint                   string
	MCPQoderHint                string
	MCPTraeHint                 string
	MCPVSCodeHint               string
	MCPWindsurfHint             string
	MCPWorkBuddyHint            string
	MCPZCodeHint                string
	MCPClientLabel              string
	MCPPreviewHint              string

	MCPTransferDirectory       string
	MCPTransferDirectoryUnset  string
	MCPTransferDirectoryChoose string
	TransferPathEnter          string
	TransferPathDesc           string
	TransferPathAbsoluteFmt    string
	TransferPathNotDirFmt      string
	TransferPathChanged        string
	TransferPathDuplicate      string

	MCPModeAllowAll    string
	MCPAllowAllTitle   string
	MCPAllowAllBody    string
	MCPAllowAllConfirm string
	MCPAllowAllWarning string

	// Agents that work without the window (motty mcp-serve).
	AgentsTitle              string
	AgentsDescription        string
	AgentMacUpgrade          string
	AgentAllowAllBody        string
	AgentAllowAllWarning     string
	AgentMode                string
	AgentModeDesc            string
	AgentModeObserve         string
	AgentModeRun             string
	AgentTransfer            string
	AgentTransferNoneDesc    string
	AgentTransferDesc        string
	AgentTransferAdd         string
	AgentTransferRemove      string
	AgentTransferChoose      string
	AgentHosts               string
	AgentHostsNone           string
	AgentHostsFollow         string
	AgentHostsAll            string
	AgentHostsNoneDesc       string
	AgentHostsSelect         string
	AgentHostsClose          string
	AgentHostsCountFmt       string
	AgentHostsSearch         string
	AgentHostsSearchCountFmt string
	AgentHostsSearchEmpty    string
	AgentHostsEmpty          string
	AgentHostsSearchHint     string
	AgentConfig              string
	AgentConfigDesc          string
	AgentCommandPath         string
	AgentCommandPathDesc     string
	AgentCommandPathAuto     string
	AgentActivity            string
	AgentActivityNone        string
	AgentActivityDesc        string
	AgentActivityClear       string
	AgentOutcomeOK           string
	AgentOutcomeFailed       string
	AgentOutcomeRefused      string

	// The provider picker's two columns: the providers Motty supports itself and
	// the sponsored entries. FormGetKey is the button beside the key field of a
	// form filled from a sponsor, which opens where the sponsor's readers get
	// a key.
	FormPresetSupported string
	FormPresetSponsors  string
	FormGetKey          string
}
