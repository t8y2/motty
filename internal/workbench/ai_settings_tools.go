package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"motty/internal/ai/gate"
	"motty/internal/ai/store"
	"motty/internal/ai/tools"
	"motty/internal/i18n"
)

var mcpSettingIDs = [...]string{"mcp_enabled", "mcp_mode", "mcp_port", "mcp_approval_notify"}

const externalMCPSettingsReason = "External MCP clients cannot change MCP settings because doing so may interrupt the current MCP connection. Change this setting in Motty or with the built-in AI assistant."

// settingsResult encodes only the public facts selected by the settings tool.
func settingsResult(fields map[string]any) gate.Result {
	data, err := json.Marshal(fields)
	if err != nil {
		return gate.Result{Text: "settings response failed", IsError: true}
	}
	return gate.Result{Text: string(data), Structured: data}
}

// preferencePath uses the same localized navigation labels in searches and approvals.
func preferencePath(s *State, row aiPreference) []string {
	path := []string{s.messages.SettingsTitle, s.settingsCategoryName(row.category)}
	if row.tab != settingsTabNone {
		path = append(path, s.settingsTabLabel(row.tab))
	}
	if row.section != "" && row.section != row.title {
		path = append(path, row.section)
	}
	// The path follows the UI, even when the public key describes the inverse.
	if row.id == "animations_off" {
		return append(path, s.messages.SettingsAnimations)
	}
	path = append(path, row.title)
	return path
}

// readAISettings joins the public values to the settings page's localized search index.
func readAISettings(s *State, source *aiBackend, a tools.SettingsArgs, writable bool, saved *savedState, live *aiSettings, external bool) gate.Result {
	return readAISettingsWithSyncScope(s, source, a, writable, saved, live, external, !s.syncScopeOpaque())
}

func readAISettingsWithSyncScope(s *State, source *aiBackend, a tools.SettingsArgs, writable bool, saved *savedState, live *aiSettings, external, syncScopeAvailable bool) gate.Result {
	type key struct {
		category settingsCategory
		tab      settingsTab
		label    string
	}
	index := make(map[key]settingsEntry)
	values := s.ai.settings
	if live != nil {
		values = *live
	}
	s.eachSettingsEntryWithAI(&values, func(e settingsEntry) {
		if e.category == settingsConnection && e.label == s.messages.X11RemoteAllowedDevices {
			return
		}
		index[key{e.category, e.tab, e.label}] = e
	})
	query := strings.ToLower(a.Query)
	switch query {
	case "settings", "preferences", "设置", "配置", "設定", "設置", "全部", "all", "*", "настройки", "параметры", "все", "всё":
		query = ""
	}
	terms := strings.Fields(query)
	const pageSize = 12
	total := 0
	writableIDs := []string{}
	results := make([]any, 0, pageSize)
	rows := publicPreferences(s, &s.pristine, saved != nil, values)
	if saved != nil {
		defaults := make(map[string]any, len(rows))
		for _, row := range rows {
			defaults[row.id] = row.stored
		}
		rows = publicPreferences(s, saved, true, values)
		for i, row := range rows {
			rows[i].current, rows[i].stored = row.stored, defaults[row.id]
		}
	}
	if i := slices.IndexFunc(rows, func(row aiPreference) bool { return row.id == query }); i >= 0 {
		rows = rows[i : i+1]
	}
	for _, row := range rows {
		if live == nil && (row.category == settingsAssistant || row.category == settingsMCP) {
			continue
		}
		path := preferencePath(s, row)
		e := index[key{row.category, row.tab, path[len(path)-1]}]
		if row.id == tools.TabDoubleClick {
			e.description = "duplicate_terminal attempts to reuse the current SSH connection. duplicate opens a separate session and may require authentication. Clarify ambiguous copy requests. Reuse is not guaranteed."
		}
		if !matchesPreference(row, path, e, query, terms) {
			continue
		}
		total++
		reason := ""
		if !syncScopeAvailable && strings.HasPrefix(row.id, "sync_scope_") {
			reason = "sync settings unavailable"
		} else if external && slices.Contains(mcpSettingIDs[:], row.id) {
			reason = externalMCPSettingsReason
		} else if writable {
			reason = preferenceUnavailable(s, row)
		}
		allowed := writable && reason == ""
		if allowed {
			writableIDs = append(writableIDs, row.id)
		}
		if total <= a.Offset || len(results) >= pageSize {
			continue
		}
		item := map[string]any{"id": row.id, "title": row.title, "path": path, "writable": allowed}
		if reason != "" {
			item["unavailable_reason"] = reason
		}
		if syncScopeAvailable || !strings.HasPrefix(row.id, "sync_scope_") {
			item["current"] = row.current
		}
		item["default"] = row.stored
		if options, ok := row.choices.([]aiPreferenceChoice); ok {
			labels := make(map[string]string, len(options))
			for _, option := range options {
				labels[option.value] = option.label
			}
			item["choices"] = labels
		} else if row.choices != nil {
			item["choices"] = row.choices
		}
		if e.description != "" {
			item["description"] = e.description
		}
		if row.id == tools.TabDoubleClick {
			tabActionDetails(s, source, item)
		}
		results = append(results, item)
	}
	response := map[string]any{"results": results, "total": total, "writable_ids": writableIDs}
	if live == nil && saved == nil {
		response["ai_settings_unavailable"] = true
	}
	if len(results) > 0 && a.Offset+len(results) < total {
		response["next_offset"] = a.Offset + len(results)
	}
	return settingsResult(response)
}

// preferenceAIValues reads the AI settings without opening the application store or saving the window.
func preferenceAIValues(s *State) (aiSettings, error) {
	if s.ai.store != nil {
		return loadAISettings(s.ai.store)
	}
	path := s.options.AIStorePath
	if path == "" {
		path = filepath.Join(filepath.Dir(s.options.StatePath), "ai.db")
	}
	if !browserPlatform() {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			return defaultAISettings(), nil
		} else if err != nil {
			return aiSettings{}, err
		}
	}
	values, err := store.ReadSettings(path, aiSettingKeys[:]...)
	if err != nil {
		return aiSettings{}, err
	}
	return decodeAISettings(values), nil
}

// matchesPreference accepts the same search terms as the UI plus stable IDs,
// path components and common phrases for the SSH copy workflow.
func matchesPreference(row aiPreference, path []string, e settingsEntry, query string, terms []string) bool {
	if query == "" || query == row.id {
		return true
	}
	haystack := strings.ToLower(strings.Join(path[1:], " ") + " " + row.id + " " + strings.ReplaceAll(row.id, "_", " ") + " " + e.description + " " + e.search)
	switch row.id {
	case "terminal_font_size":
		haystack += " 终端字体大小 终端文字大小 終端字體大小 終端字型大小 字号 字號 размер шрифта терминала"
	case "interface_text_size":
		haystack += " 界面字号 界面字体大小 介面字體大小 介面字型大小 interface font size размер шрифта интерфейса"
	case "connection_keepalive_seconds":
		haystack += " ssh keepalive keep alive ssh保活 心跳"
	case "terminal_scrollback":
		haystack += " 滚动缓冲区 历史行数 回滚行数 捲動緩衝區 scrollback lines буфер прокрутки строк истории"
	case tools.TabDoubleClick:
		for _, term := range []string{"双击标签", "雙擊分頁", "按兩下分頁", "免密", "再次登录", "复用", "重用", "another login", "reuse ssh", "duplicate terminal", "new tab"} {
			if strings.Contains(query, term) {
				return true
			}
		}
		for _, label := range row.choices.(map[string]string) {
			haystack += " " + strings.ToLower(label)
		}
	}
	for _, term := range terms {
		if !strings.Contains(haystack, term) && !strings.Contains(strings.ReplaceAll(haystack, " ", ""), term) {
			return false
		}
	}
	return true
}

// tabActionDetails diagnoses reuse without opening a terminal or reading credentials.
func tabActionDetails(s *State, source *aiBackend, item map[string]any) {
	item["scope"] = "global"
	item["effective"] = "next double-click"
	item["share_connections"] = s.shareConnections.String()
	item["ssh_reuse"] = "unknown"
	if source != nil {
		session, err := source.session("")
		switch {
		case err != nil || !hasTerminalSource(session):
			item["ssh_reuse"] = "source unavailable"
		case session.isLocal():
			item["ssh_reuse"] = "not applicable"
		default:
			reason := duplicateTerminalRestriction(s, session)
			if reason == "" {
				reason = duplicateSSHRestriction(s, session)
			}
			if reason != "" {
				item["ssh_reuse"] = "blocked"
				item["reason"] = reason
			} else {
				item["ssh_reuse"] = "can attempt; server may refuse a new channel"
			}
		}
	}
}

// desktopSettings binds approval and the final compare-and-save to the same window.
func desktopSettings(s *State, source *aiBackend, window *hubWindow, writable, external bool) func(context.Context, string, []byte) gate.Result {
	approve := s.aiApprover
	if window != nil {
		approve = window.approve
	}
	return desktopSettingsWithApprover(s, source, writable, external, approve)
}

func desktopSettingsWithApprover(s *State, source *aiBackend, writable, external bool, approve gate.Approver) func(context.Context, string, []byte) gate.Result {
	return func(ctx context.Context, name string, raw []byte) gate.Result {
		a, err := tools.DecodeSettings(name, raw)
		if err != nil {
			return gate.Result{Text: err.Error(), IsError: true}
		}
		if name == tools.NameSettingsSet && external && slices.Contains(mcpSettingIDs[:], a.ID) {
			return gate.Result{Text: externalMCPSettingsReason, IsError: true, Denied: true}
		}
		if name != tools.NameSettingsSet {
			result, err := aiCall(s, ctx, func() (gate.Result, error) {
				syncScopeErr := s.refreshSyncScopeFromStore()
				live, err := preferenceAIValues(s)
				var livePtr *aiSettings
				if err == nil {
					livePtr = &live
				}
				return readAISettingsWithSyncScope(s, source, a, writable, nil, livePtr, external, syncScopeErr == nil && !s.syncScopeOpaque()), nil
			})
			if err != nil {
				return gate.Result{Text: err.Error(), IsError: true}
			}
			return result
		}
		if !writable {
			return gate.Result{Text: "read-only settings", Denied: true, IsError: true}
		}
		request, err := aiCall(s, ctx, func() (gate.Request, error) {
			row, err := checkedPreference(s, a)
			if err != nil {
				return gate.Request{}, err
			}
			if sameSettingValue(row.current, a.Value) {
				return gate.Request{}, nil
			}
			if _, err := preparePreference(s, row, a.Value, ctx); err != nil {
				return gate.Request{}, err
			}
			return gate.Request{Tool: name, Kind: tools.HostWrite, Summary: preferenceSummary(s, row, a.Value)}, nil
		})
		if err != nil {
			return gate.Result{Text: err.Error(), IsError: true}
		}
		if request.Tool == "" {
			return settingsResult(map[string]any{"status": "unchanged", "current": a.Expected})
		}
		// A session grant or full MCP access never substitutes for this one decision.
		allowed, _, err := approve(ctx, request)
		if err != nil || !allowed {
			return gate.Result{Text: "settings change denied or cancelled", IsError: true, Denied: true}
		}
		confirmed := func() (gate.Result, error) {
			for _, updated := range publicPreferences(s, &s.pristine, false, s.ai.settings) {
				if updated.id == a.ID && sameSettingValue(updated.current, a.Value) {
					return settingsResult(map[string]any{"status": "saved", "current": updated.current, "previous": a.Expected}), nil
				}
			}
			return gate.Result{}, fmt.Errorf("setting not confirmed: search again")
		}
		var pending chan bool
		result, err := aiCall(s, ctx, func() (gate.Result, error) {
			row, err := checkedPreference(s, a)
			if err != nil {
				return gate.Result{}, err
			}
			commit, err := preparePreference(s, row, a.Value, ctx)
			if err != nil {
				return gate.Result{}, err
			}
			if a.ID == "shortcut_global_toggle" && s.options.GlobalShortcutPortal != nil && a.Value != "—" {
				chord, ok := parsePreferenceChord(a.Value.(string))
				global, valid := chordToGlobalShortcut(chord)
				if !ok || !valid {
					return gate.Result{}, fmt.Errorf("invalid global shortcut")
				}
				pending = make(chan bool, 1)
				err := bindGlobalToggleShortcutChecked(s, chord, global, toggleEdit, func() bool {
					return !s.closed && !s.callbacksClosed.Load() && !callEnded(ctx) && s.globalToggleLabel() == row.current &&
						s.shortcuts.boundAction(chord) == shortcutNone && s.snippetNamed(chord) == ""
				}, func(ok bool) {
					pending <- ok
				})
				return gate.Result{}, err
			}
			if !commit() {
				return gate.Result{}, fmt.Errorf("change cancelled or save failed; the setting may be active in this window, search again before retrying")
			}
			return confirmed()
		})
		if err != nil {
			return gate.Result{Text: err.Error(), IsError: true}
		}
		if pending != nil {
			select {
			case ok := <-pending:
				if !ok {
					return gate.Result{Text: "global shortcut change cancelled or not confirmed", IsError: true}
				}
			case <-ctx.Done():
				return gate.Result{Text: "global shortcut change cancelled", IsError: true}
			}
			result, err = aiCall(s, ctx, confirmed)
			if err != nil {
				return gate.Result{Text: err.Error(), IsError: true}
			}
		}
		return result
	}
}

// savedSettings serves read-only requests when there is no window to approve edits.
func savedSettings(hosts *headlessHosts) func(context.Context, string, []byte) gate.Result {
	return func(ctx context.Context, name string, raw []byte) gate.Result {
		if name == tools.NameSettingsSet {
			return gate.Result{Text: "no approval UI", IsError: true, Denied: true}
		}
		a, err := tools.DecodeSettings(name, raw)
		if err != nil {
			return gate.Result{Text: err.Error(), IsError: true}
		}
		saved, base, err := hosts.load(false)
		if err != nil {
			return gate.Result{Text: "settings unavailable", IsError: true}
		}
		language, _ := languageChoice(saved.Language)
		s := &State{language: language, messages: i18n.For(language), shareConnections: shareConnectionsPolicyFromString(saved.ShareConnections)}
		s.persisted.base = base
		return readAISettings(s, nil, a, false, &saved, nil, true)
	}
}
