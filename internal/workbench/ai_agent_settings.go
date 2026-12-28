package workbench

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/ai/gate"
	"motty/internal/ai/store"
	"motty/internal/i18n"
)

// The settings of the MCP server that works without the window (`motty
// mcp-serve`, see agent_mcp.go): what agents may do, which hosts they have, the
// client configuration that starts it, and what they did.

var (
	hitAISetAgentCopyEntry = tree.ID(aiSettingsHits, "ai-set-agent-copy-entry")
	hitAISetAgentCopy      = tree.ID(aiSettingsHits, "ai-set-agent-copy")
	hitAISetAgentClear     = tree.ID(aiSettingsHits, "ai-set-agent-clear")
	hitAISetAgentHostsView = tree.ID(aiSettingsHits, "ai-set-agent-hosts-view")
	hitAISetAgentCommand   = tree.ID(aiSettingsHits, "ai-set-agent-command")

	hitAISetAgentTransferAdd   = tree.ID(aiSettingsHits, "ai-set-agent-transfer-add")
	hitAISetAgentTransferEnter = tree.ID(aiSettingsHits, "ai-set-agent-transfer-enter")
	hitAISetAgentTransferEdit  = func() (ids [maxAgentTransferRoots]gfx.ID) {
		for i := range ids {
			ids[i] = tree.ID(aiSettingsHits, "ai-set-agent-transfer-edit-"+strconv.Itoa(i))
		}
		return
	}()
	hitAISetAgentTransferRemove = func() (ids [maxAgentTransferRoots]gfx.ID) {
		for i := range ids {
			ids[i] = tree.ID(aiSettingsHits, "ai-set-agent-transfer-remove-"+strconv.Itoa(i))
		}
		return
	}()
)

// maxAgentTransferRoots bounds the folder list so every row has a fixed control
// identity.
const maxAgentTransferRoots = 8

// agentAuditShown is how many of the latest calls the page lists.
const agentAuditShown = 5

var agentHostModeChoices = [...]agentHostMode{agentHostModeNone, agentHostModeFollow, agentHostModeAll}

func (state *State) agentHostModeLabel(mode agentHostMode) string {
	switch mode {
	case agentHostModeNone:
		return state.messages.AISettings.AgentHostsNone
	case agentHostModeAll:
		return state.messages.AISettings.AgentHostsAll
	}
	return state.messages.AISettings.AgentHostsFollow
}

// applyAgentHostMode stores a bulk choice and persists it. A refused save puts
// the mode and the per-host permissions back, so the page, the running server
// and the file keep describing the same access.
func (state *State) applyAgentHostMode(mode agentHostMode) {
	previousMode, previousHosts := state.agentHostMode, maps.Clone(state.agentHosts)
	state.setAgentHostMode(mode)
	if err := state.saveWithResult(); err != nil {
		state.agentHostMode, state.agentHosts = previousMode, previousHosts
		state.showActionFailure(state.messages.AISettings.AgentsTitle, err, state.messages.ActionFeedback.SaveFailed)
		return
	}
	state.syncWebAgentHosts()
}

// toggleAgentHostAccess opens or closes one host to agents and persists it.
// The per-host change replaces a bulk mode, since it breaks what the bulk mode
// promised; a refused save puts the mode and the per-host permissions back.
func (state *State) toggleAgentHostAccess(host Host) {
	if !host.supportsAgent() {
		return
	}
	previousMode, previousHosts := state.agentHostMode, maps.Clone(state.agentHosts)
	state.agentHostMode = agentHostModeFollow
	state.setAgentAccess(host, !state.agentHosts[host.CatalogID])
	if err := state.saveWithResult(); err != nil {
		state.agentHostMode, state.agentHosts = previousMode, previousHosts
		state.showActionFailure(state.messages.AISettings.AgentsTitle, err, state.messages.ActionFeedback.SaveFailed)
		return
	}
	state.syncWebAgentHosts()
}

// aiAgentClick handles the controls of the group that are not its mode choice.
func (state *State) aiAgentClick(id gfx.ID) bool {
	switch id {
	case hitAISetAgentCopy:
		state.aiCopyText(hitAISetAgentCopy, state.aiAgentPreview())
	case hitAISetAgentCopyEntry:
		if state.ai.cfg.agentClient.serverPath() != "" {
			state.aiCopyText(id, state.aiAgentExport(true))
		}
	case hitAISetAgentClear:
		if db, err := state.aiStore(); err == nil && db.ClearAudit() == nil {
			state.aiWrote()
		}
	case hitAISetAgentHostsView:
		state.openAgentHostsView()
	case hitAISetAgentTransferAdd:
		state.addAgentTransferRoot()
	case hitAISetAgentTransferEnter:
		state.editAgentTransferRoot(-1)
	default:
		for index, edit := range hitAISetAgentTransferEdit {
			if id == edit {
				state.editAgentTransferRoot(index)
				return true
			}
		}
		for index, remove := range hitAISetAgentTransferRemove {
			if id == remove {
				state.removeAgentTransferRoot(index)
				return true
			}
		}
		return false
	}
	return true
}

// addAgentTransferRoot lets the user pick a local folder agents may transfer
// files within. A canceled picker changes nothing.
func (state *State) addAgentTransferRoot() {
	if len(state.ai.agentTransferRoots) >= maxAgentTransferRoots {
		return
	}
	directory, err := state.options.OpenDirectory(app.OpenDirectoryOptions{Title: state.messages.AISettings.AgentTransferChoose})
	if err != nil || directory == "" {
		return
	}
	if !state.saveAgentTransferRoot(-1, "", directory) {
		state.showActionWarning(state.messages.AISettings.AgentTransfer, state.ai.cfg.notice)
		state.ai.cfg.notice = ""
	}
}

func sameAgentTransferRoot(left, right string) bool {
	if left == right {
		return true
	}
	leftPath, leftErr := expandTransferRoot(left)
	rightPath, rightErr := expandTransferRoot(right)
	return leftErr == nil && rightErr == nil && sameDirectoryTreeLocation(true, leftPath, rightPath)
}

func (state *State) removeAgentTransferRoot(index int) {
	roots := state.ai.agentTransferRoots
	if index < 0 || index >= len(roots) {
		return
	}
	// Older lists may grant the same directory through multiple spellings.
	directory := roots[index]
	state.putAgentTransferRoots(slices.DeleteFunc(slices.Clone(roots), func(root string) bool {
		return sameAgentTransferRoot(root, directory)
	}))
}

func (state *State) putAgentTransferRoots(roots []string) bool {
	value := ""
	if len(roots) > 0 {
		encoded, _ := json.Marshal(roots)
		value = string(encoded)
	}
	return state.aiPut(agentTransferRootsSetting, value)
}

// A negative index adds a folder; an existing row edits just that entry.
func (state *State) editAgentTransferRoot(index int) {
	roots := state.ai.agentTransferRoots
	if index >= len(roots) || index < 0 && len(roots) >= maxAgentTransferRoots {
		return
	}
	original := ""
	if index >= 0 {
		original = roots[index]
	}
	state.openMCPTransferRootForm(state.messages.AISettings.AgentTransfer, original, func(state *State, directory string) bool {
		return state.saveAgentTransferRoot(index, original, directory)
	})
}

func (state *State) saveAgentTransferRoot(index int, original, directory string) bool {
	roots := state.ai.agentTransferRoots
	full := index < 0 && len(roots) >= maxAgentTransferRoots
	changed := index >= 0 && (index >= len(roots) || roots[index] != original)
	if full || changed {
		state.ai.cfg.notice = state.messages.AISettings.TransferPathChanged
		return false
	}
	for i, root := range roots {
		if i != index && sameAgentTransferRoot(root, directory) {
			state.ai.cfg.notice = state.messages.AISettings.TransferPathDuplicate
			return false
		}
	}
	if index < 0 {
		return state.putAgentTransferRoots(append(slices.Clone(roots), directory))
	}
	if directory == original {
		return true
	}
	updated := slices.Clone(roots)
	updated[index] = directory
	return state.putAgentTransferRoots(updated)
}

// applyAIAgentMode stores the stdio server's access level the choice already
// wrote; a running server reads it before its next call and tells its client
// when the tools changed. Full access is asked for, not written: the
// confirmation stores it.
func (state *State) applyAIAgentMode(mode gate.Mode) {
	switch mode {
	case gate.ModeAllowAll:
		if state.ai.settings.agentMode != gate.ModeAllowAll {
			state.ai.cfg.dialog = aiDialogAgentAllowAll
		}
	case gate.ModeAsk:
		state.aiPut(agentModeSetting, AgentModeCommands)
	default:
		state.aiPut(agentModeSetting, AgentModeReadOnly)
	}
}

// agentExecutable is the program a client has to start.
func (state *State) agentExecutable() string {
	path, err := state.options.Executable()
	if err != nil {
		return "motty"
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	return path
}

// agentHostLabels are the names of the hosts open to agents, in catalog order.
// The labels are cached separately so a large catalog never becomes one giant
// wrapping text run.
func (state *State) agentHostLabels() []string {
	const offset, prime = 14695981039346656037, 1099511628211
	hash, count := uint64(offset), 0
	for index := range state.hosts {
		host := &state.hosts[index]
		if !host.supportsAgent() || !state.agentHosts[host.CatalogID] {
			continue
		}
		count++
		for i := 0; i < len(host.Label); i++ {
			hash = (hash ^ uint64(host.Label[i])) * prime
		}
		hash = (hash ^ 0xff) * prime
	}
	cache := &state.ai.agentSummary
	if cache.hostsCount != count || cache.hostsHash != hash {
		cache.hostsHash, cache.hostsCount = hash, count
		cache.hosts = make([]string, 0, count)
		for index := range state.hosts {
			host := &state.hosts[index]
			if host.supportsAgent() && state.agentHosts[host.CatalogID] {
				cache.hosts = append(cache.hosts, host.Label)
			}
		}
	}
	return cache.hosts
}

// agentSummary caches the texts the page shows about agents, which are made of
// data that changes rarely, so that painting an unchanged page allocates nothing.
type agentSummary struct {
	hostsHash  uint64
	hostsCount int
	hosts      []string

	lines    []string
	language i18n.Language
}

// agentAuditLines are the latest calls as the page shows them, in the language
// of the window; a reload of the log or a change of language rebuilds them.
func (state *State) agentAuditLines() []string {
	cache := &state.ai.agentSummary
	entries := state.ai.agentAudit
	if len(entries) == 0 {
		return nil
	}
	if cache.lines == nil || cache.language != state.language {
		cache.lines = cache.lines[:0]
		for _, entry := range entries[:min(len(entries), agentAuditShown)] {
			cache.lines = append(cache.lines, agentAuditLine(entry, state.messages.AISettings))
		}
		cache.language = state.language
	}
	return cache.lines
}

// paintAIAgentActivity is the agents' calls, kept for a while without their
// output, and the way to clear them.
func (state *State) paintAIAgentActivity(page *settingsPage) {
	pal, m := state.pal, state.messages.AISettings
	entries := state.ai.agentAudit
	activity := m.AgentActivityNone
	if len(entries) > 0 {
		activity = m.AgentActivityDesc
	}
	page.group(m.MCPSecActivity, func() {
		page.mcpFrame(m.AgentActivity, activity, pal.muted, func() {
			page.button(hitAISetAgentClear, m.AgentActivityClear, aiButtonOutline, len(entries) == 0)
		})
		if len(entries) == 0 {
			return
		}
		page.separator()
		ui.Column().Pad(18).Gap(4).Children(func() {
			for _, line := range state.agentAuditLines() {
				ui.Wrap(line).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(16)
			}
		})
	})
}

// agentCommandSetting is the executable path written into the stdio client
// configuration in ai.db; empty uses the running Motty.
const agentCommandSetting = "ai.mcp.stdio.command"

// Paths are resolved when settings opens; painting only reuses the program and
// the rendered configuration until the client choice or command path changes.
func (state *State) aiAgentPreview() string {
	cfg := &state.ai.cfg
	command := strings.TrimSpace(state.ai.settings.agentCommand)
	if cfg.agentPreviewConfig == "" || cfg.agentPreviewClient != cfg.agentClient || cfg.agentPreviewCmd != command {
		cfg.agentPreviewClient = cfg.agentClient
		cfg.agentPreviewCmd = command
		cfg.agentPreviewConfig = state.aiAgentExport(false)
	}
	return cfg.agentPreviewConfig
}

func (state *State) aiAgentExport(entryOnly bool) string {
	cfg := &state.ai.cfg
	program := strings.TrimSpace(state.ai.settings.agentCommand)
	if program == "" {
		program = cfg.agentProgram
	}
	if program == "" {
		program = "motty"
	}
	return aiAgentConfigForDataDir(cfg.agentClient, program, cfg.agentDataDir, entryOnly)
}

func (state *State) aiBeginAgentCommandEdit() {
	cfg := &state.ai.cfg
	if cfg.agentCmdEditing {
		return
	}
	cfg.agentCmdInput = newAgentCommandInput(state.ai.settings.agentCommand)
	cfg.agentCmdInput.SetSelection(text.Range{Start: 0, End: cfg.agentCmdInput.RuneCount()})
	cfg.agentCmdEditing = true
}

func (state *State) aiCommitAgentCommand() {
	cfg := &state.ai.cfg
	if !cfg.agentCmdEditing {
		return
	}
	cfg.agentCmdEditing = false
	value := strings.TrimSpace(cfg.agentCmdInput.String())
	cfg.agentCmdInput = newAgentCommandInput("")
	if value == state.ai.settings.agentCommand {
		return
	}
	state.aiPut(agentCommandSetting, value)
}

func (state *State) declareAIAgentCommandField() ui.Box {
	cfg := &state.ai.cfg
	state.bindAIInputFields()
	if !cfg.agentCmdEditing {
		stored := state.ai.settings.agentCommand
		if cfg.agentCmdInput.String() != stored {
			cfg.agentCmdInput.SetSelection(text.Range{Start: 0, End: cfg.agentCmdInput.RuneCount()})
			cfg.agentCmdInput.Insert(stored)
		}
	}
	m := state.messages.AISettings
	return ui.TextField(&cfg.agentCmdField, m.AgentCommandPath, m.AgentCommandPathAuto, ui.WithID(hitAISetAgentCommand)).
		Size(240, 32)
}

// agentAuditLine is one call of the activity list: when, which host, which tool,
// the command or path, and how it ended.
func agentAuditLine(entry store.AuditEntry, m i18n.AISettingsMessages) string {
	outcome := m.AgentOutcomeOK
	switch entry.Outcome {
	case store.AuditFailed:
		outcome = m.AgentOutcomeFailed
	case store.AuditRefused:
		outcome = m.AgentOutcomeRefused
	}
	what := entry.Tool
	if entry.Summary != "" {
		what += " " + entry.Summary
	}
	host := entry.HostLabel
	if host == "" {
		host = "-"
	}
	return fmt.Sprintf("%s  %s  %s — %s", entry.At.Local().Format(time.DateTime), host, what, outcome)
}

// aiCopyText puts text on the clipboard and remembers which button did, so the
// button can say it worked.
func (state *State) aiCopyText(target gfx.ID, value string) {
	cfg := &state.ai.cfg
	cfg.copyTarget = target
	if err := state.options.SetClipboardText(value); err != nil {
		cfg.copied = aiCopyFailed
		return
	}
	cfg.copied = aiCopyDone
}

// aiAgentConfig is what a client needs to start `motty mcp-serve` itself: the
// program and its one argument. There is no address and no token. The forms
// follow each client's own way of naming a program to start; clients whose
// stdio form is not documented get the common mcpServers entry.
func aiAgentConfig(client aiMCPClient, executable string) string {
	return aiAgentConfigForDataDir(client, executable, "", false)
}

func aiAgentConfigForDataDir(client aiMCPClient, executable, dataDir string, entryOnly bool) string {
	const name = "motty-hosts"
	args := []string{"mcp-serve"}
	if dataDir != "" {
		args = append(args, "--data-dir", dataDir)
	}
	words := []string{shellWord(executable)}
	for _, argument := range args {
		words = append(words, shellWord(argument))
	}
	commandLine := strings.Join(words, " ")
	arguments, _ := json.Marshal(args)
	switch client {
	case aiMCPClaude:
		return "claude mcp add " + name + " -- " + commandLine
	case aiMCPCodeBuddy:
		return "codebuddy mcp add --scope local -- " + name + " " + commandLine
	case aiMCPCodex:
		// JSON string escaping is also valid for TOML basic strings.
		command, _ := json.Marshal(executable)
		return fmt.Sprintf("[mcp_servers.%s]\ncommand = %s\nargs = %s", name, command, arguments)
	case aiMCPDeepSeek:
		command, _ := json.Marshal(executable)
		return fmt.Sprintf("- insert:\n    - id: mcp-%s\n      name: '@deepseek-ai/dsh-mcp-client'\n      config:\n        serverName: %s\n        transport: stdio\n        command: %s\n        args: %s", name, name, command, arguments)
	}
	server := map[string]any{"command": executable, "args": args}
	switch client {
	case aiMCPZCode, aiMCPTrae, aiMCPQoder, aiMCPWorkBuddy, aiMCPVSCode:
		server["type"] = "stdio"
	case aiMCPOpenCode:
		server = map[string]any{"type": "local", "command": append([]string{executable}, args...), "enabled": true}
	case aiMCPCherry:
		server["type"], server["name"] = "stdio", name
	}
	return client.serverJSON(name, server, entryOnly)
}

var plainShellWord = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=,\\-]+$`)

// shellWord quotes a path for the command line of the user's shell, so a path
// with a space survives: double quotes where the shell is Windows', single
// quotes elsewhere.
func shellWord(word string) string {
	if plainShellWord.MatchString(word) {
		return word
	}
	if runtime.GOOS == "windows" {
		return `"` + strings.ReplaceAll(word, `"`, `\"`) + `"`
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

// executableOf is Options.Executable's default.
func executableOf() (string, error) { return os.Executable() }

// paintAgentTransferRoots is the list of local folders agents may transfer files
// within. The rows are offered under any access level so the setting can be
// found, but the service uses them only under full access.
func (state *State) paintAgentTransferRoots(page *settingsPage) {
	pal, m := state.pal, state.messages.AISettings
	roots := state.ai.agentTransferRoots
	description := m.AgentTransferDesc
	if len(roots) == 0 {
		description = m.AgentTransferNoneDesc
	}
	page.mcpFrame(m.AgentTransfer, description, pal.muted, func() {
		ui.Row().Gap(8).Children(func() {
			page.button(hitAISetAgentTransferAdd, m.AgentTransferAdd, aiButtonOutline, len(roots) >= maxAgentTransferRoots)
			page.button(hitAISetAgentTransferEnter, m.TransferPathEnter, aiButtonOutline, len(roots) >= maxAgentTransferRoots)
		})
	})
	for index, root := range roots[:min(len(roots), maxAgentTransferRoots)] {
		page.separator()
		ui.Row().FillWidth().PadSides(8, 18, 8, 18).Gap(12).Items(ui.Center).Children(func() {
			ui.Wrap(root).FontSize(metrics.FontSizeS).LineHeight(16).Color(pal.text).Grow(1)
			page.button(hitAISetAgentTransferEdit[index], m.ProviderEdit, aiButtonOutline, false).Shrink(0)
			page.button(hitAISetAgentTransferRemove[index], m.AgentTransferRemove, aiButtonOutline, false).Shrink(0)
		})
	}
}
