package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"motty/internal/ai/agent"
	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/tools"
	"motty/internal/i18n"
)

const changeTabAction = `{"id":"tab_double_click","expected_current":"duplicate","value":"duplicate_terminal"}`
const searchTabAction = `{"query":"tab_double_click"}`

// TestAISettingsAssistant checks Ask reads and an approved Agent edit through the model loop.
func TestAISettingsAssistant(t *testing.T) {
	model := &scriptedModel{turn: func(index int, r llm.Request) []llm.Event {
		switch index {
		case 0:
			for _, spec := range r.Tools {
				if spec.Name == tools.NameSettingsSet {
					t.Error("Ask offers settings_set")
				}
			}
			return toolTurn(tools.NameSettingsSearch, `{"query":"帮我把双击标签页设置为不需要重新输入密码的复制到新标签页"}`)
		case 2:
			return toolTurn(tools.NameSettingsSet, changeTabAction)
		}
		return textTurn("done")
	}}
	s, _ := assistantTestSession(t, model)
	s.tabDoubleClick = tabDoubleClickDuplicate
	s.shareConnections = shareConnectionsOff
	s.setAIPanelVisibility(true)
	ask(s, "双击标签页", agent.ModeAsk)
	pumpUntil(t, s, "settings reads", func() bool { return s.ai.run == nil })
	var output string
	for _, item := range s.ai.items {
		output += item.result
	}
	if !strings.Contains(output, "tab_double_click") || !strings.Contains(output, `"choices"`) || !strings.Contains(output, `"description"`) || !strings.Contains(output, "blocked") {
		t.Fatalf("missing settings facts: %s", output)
	}
	ask(s, "reuse SSH", agent.ModeAgent)
	pumpUntil(t, s, "settings approval", func() bool { return len(s.ai.approvals) > 0 || s.ai.run == nil })
	if len(s.ai.approvals) != 1 || s.tabDoubleClick != tabDoubleClickDuplicate {
		t.Fatal("expected approval before edit")
	}
	request := s.ai.approvals[0].request
	want := "[Settings] → [Terminal] → [Behavior] → [Tabs] → [Double-click a tab]\n[Current value]: Duplicate Tab → [Target value]: Duplicate current terminal"
	if request.Summary != want || request.SessionLabel != "" {
		t.Fatalf("missing setting diff: %s", request.Summary)
	}
	s.aiAnswerApproval(true)
	pumpUntil(t, s, "save", func() bool { return s.ai.run == nil })
	result := savedSettings(newHeadlessHosts(s.options.StatePath))(t.Context(), tools.NameSettingsSearch, []byte(searchTabAction))
	if s.tabDoubleClick != tabDoubleClickTerminal || s.shareConnections != shareConnectionsOff || !strings.Contains(result.Text, `"current":"duplicate_terminal"`) {
		t.Fatalf("read-back failed: %s", result.Text)
	}
}

// TestAISettingsMCP checks that full access never grants standing settings consent.
func TestAISettingsMCP(t *testing.T) {
	s, _ := assistantTestSession(t, &scriptedModel{})
	s.tabDoubleClick = tabDoubleClickDuplicate
	hub := &AIHub{mode: gate.ModeAllowAll, calls: context.Background(), windows: []*hubWindow{{state: s}}}
	for _, step := range []string{"reject", "conflict", "save failure", "unchanged", "invalid", "observe"} {
		if step == "observe" {
			hub.mode = gate.ModeObserve
		}
		raw := changeTabAction
		if step == "unchanged" {
			raw = strings.Replace(raw, "duplicate_terminal", "duplicate", 1)
		}
		if step == "invalid" {
			raw = strings.Replace(raw, "duplicate_terminal", "bogus", 1)
		}
		done := make(chan gate.Result, 1)
		go func() { done <- hub.dispatch(t.Context(), tools.NameSettingsSet, []byte(raw)) }()
		pumpUntil(t, s, step, func() bool { return len(s.ai.approvals) > 0 || len(done) > 0 })
		if step == "reject" || step == "conflict" || step == "save failure" {
			if len(s.ai.approvals) != 1 || s.ai.approvals[0].request.SessionLabel != "" {
				t.Fatal("missing per-change approval")
			}
			if step == "conflict" {
				s.tabDoubleClick = tabDoubleClickClose
			}
			if step == "save failure" {
				s.pauseSave++
			}
			s.aiAnswerApproval(step != "reject")
		} else if len(s.ai.approvals) > 0 {
			t.Fatalf("unexpected approval: %s", step)
		}
		pumpUntil(t, s, step, func() bool { return len(done) > 0 })
		result := <-done
		if step == "save failure" {
			s.pauseSave--
		}
		if step == "conflict" {
			if s.tabDoubleClick != tabDoubleClickClose || !strings.Contains(result.Text, "value_conflict") {
				t.Fatalf("lost concurrent edit: %+v", result)
			}
			s.tabDoubleClick = tabDoubleClickDuplicate
		}
		wantAction := tabDoubleClickDuplicate
		if step == "save failure" {
			wantAction = tabDoubleClickTerminal
		}
		if s.tabDoubleClick != wantAction || result.IsError != (step != "unchanged") || (step == "observe" || step == "reject") && !result.Denied {
			t.Fatalf("%s: %+v", step, result)
		}
		if step == "save failure" {
			s.tabDoubleClick = tabDoubleClickDuplicate
		}
	}
}

// TestAISettingsApprovalLanguage verifies that changing the UI language does not invalidate an unchanged setting.
func TestAISettingsApprovalLanguage(t *testing.T) {
	s, _ := assistantTestSession(t, &scriptedModel{})
	language := s.language
	defer s.setLanguage(language)
	s.setLanguage(i18n.English)
	s.terminalCopyOnSelect = false
	hub := &AIHub{mode: gate.ModeAllowAll, calls: context.Background(), windows: []*hubWindow{{state: s}}}
	done := make(chan gate.Result, 1)
	go func() {
		done <- hub.dispatch(t.Context(), tools.NameSettingsSet, []byte(`{"id":"terminal_copy_on_select","expected_current":false,"value":true}`))
	}()
	pumpUntil(t, s, "approval", func() bool { return len(s.ai.approvals) > 0 || len(done) > 0 })
	if len(s.ai.approvals) != 1 {
		t.Fatal("missing approval")
	}
	s.setLanguage(i18n.Chinese)
	s.aiAnswerApproval(true)
	pumpUntil(t, s, "save", func() bool { return len(done) > 0 })
	if result := <-done; result.IsError || !s.terminalCopyOnSelect {
		t.Fatalf("language change prevented save: %+v", result)
	}
}

// TestAISettingsEnumLanguage checks stable wire values and localized labels.
func TestAISettingsEnumLanguage(t *testing.T) {
	s := newTestState(t, roundTripOptions(t))
	type enumValue struct {
		current, stored string
		keys            []string
	}
	var baseline map[string]enumValue
	var englishTheme string
	for _, language := range []i18n.Language{i18n.English, i18n.Chinese, i18n.TraditionalChinese} {
		s.language, s.messages = language, i18n.For(language)
		values := make(map[string]enumValue)
		for _, row := range publicPreferences(s, &s.pristine, false, s.ai.settings) {
			options, ok := row.choices.([]aiPreferenceChoice)
			if !ok {
				continue
			}
			current, currentOK := row.current.(string)
			stored, storedOK := row.stored.(string)
			if !currentOK || !storedOK {
				t.Errorf("%s: non-string enum values %v, %v", row.id, row.current, row.stored)
			}
			keys := make([]string, 0, len(options))
			for _, option := range options {
				if slices.Contains(keys, option.value) {
					t.Errorf("%s: duplicate choice %q", row.id, option.value)
				}
				keys = append(keys, option.value)
			}
			if row.id == "theme" {
				if language == i18n.English {
					englishTheme = options[0].label
				} else if options[0].label == englishTheme {
					t.Error("theme label was not localized")
				}
			}
			if row.id == "language" {
				current = ""
			}
			values[row.id] = enumValue{current, stored, keys}
		}
		if baseline == nil {
			baseline = values
			continue
		}
		for id, want := range baseline {
			got, ok := values[id]
			if !ok || got.current != want.current || got.stored != want.stored || !slices.Equal(got.keys, want.keys) {
				t.Errorf("%s in %s: got %+v, want %+v", id, language, got, want)
			}
		}
	}
	s.setLanguage(i18n.English)
	s.appearanceMode = appearancePinnedDark
	hub := &AIHub{mode: gate.ModeAllowAll, calls: context.Background(), windows: []*hubWindow{{state: s}}}
	done := make(chan gate.Result, 1)
	go func() {
		done <- hub.dispatch(t.Context(), tools.NameSettingsSet, []byte(`{"id":"theme","expected_current":"dark","value":"light"}`))
	}()
	pumpUntil(t, s, "theme approval", func() bool { return len(s.ai.approvals) > 0 || len(done) > 0 })
	if len(s.ai.approvals) != 1 {
		t.Fatal("missing theme approval")
	}
	s.setLanguage(i18n.Chinese)
	s.aiAnswerApproval(true)
	pumpUntil(t, s, "theme save", func() bool { return len(done) > 0 })
	if result := <-done; result.IsError || s.appearanceMode != appearancePinnedLight {
		t.Fatalf("language change prevented theme save: %+v", result)
	}
}

// TestAISettingsCatalog checks discovery, read-only boundaries and private fields.
func TestAISettingsCatalog(t *testing.T) {
	s, _ := assistantTestSession(t, &scriptedModel{})
	s.terminalFontSize = 19
	s.terminalFontSizeBase = 19
	s.ai.settings.instructions = "private-instructions"
	s.x11AllowedHosts = []string{"private-device"}
	s.defaultSSHUsername = "private-user"
	s.language = i18n.Chinese
	s.messages = i18n.For(s.language)
	seen := map[string]bool{}
	for offset := 0; ; {
		result := readAISettings(s, nil, tools.SettingsArgs{Query: "settings", Offset: offset}, true, nil, &s.ai.settings, false)
		var page struct {
			Results []struct {
				ID               string
				Current, Default json.RawMessage
				Writable         bool
				Path             []string
			}
			Total       int
			Next        int      `json:"next_offset"`
			WritableIDs []string `json:"writable_ids"`
		}
		if err := json.Unmarshal(result.Structured, &page); err != nil || len(page.Results) == 0 || len(page.Results) > 12 || strings.Contains(result.Text, "private-") {
			t.Fatalf("invalid search page: %s", result.Text)
		}
		if len(page.WritableIDs) > page.Total {
			t.Fatalf("unexpected writable IDs: %v", page.WritableIDs)
		}
		for _, row := range page.Results {
			if row.Current == nil || row.Default == nil || seen[row.ID] || row.ID == "" || len(row.Path) < 3 || row.Writable != slices.Contains(page.WritableIDs, row.ID) {
				t.Fatalf("invalid or duplicate preference: %+v", row)
			}
			seen[row.ID] = true
		}
		if page.Next == 0 {
			if page.Total != len(seen) {
				t.Fatalf("total %d, got %d", page.Total, len(seen))
			}
			break
		}
		if page.Next <= offset {
			t.Fatal("pagination did not advance")
		}
		offset = page.Next
	}
	t.Logf("%d public preferences", len(seen))
	for _, id := range []string{"terminal_font_size", "ai_context_lines", "sftp_parallel", "connection_keepalive_seconds", "shortcut_copy", tools.TabDoubleClick} {
		if !seen[id] {
			t.Errorf("missing preference %s", id)
		}
	}
	for _, q := range []string{"终端字体大小", "SSH 保活", "terminal font size"} {
		result := readAISettings(s, nil, tools.SettingsArgs{Query: q}, false, nil, &s.ai.settings, false)
		if !strings.Contains(result.Text, `"id"`) || strings.Contains(result.Text, `"writable":true`) {
			t.Fatalf("query %s: %s", q, result.Text)
		}
	}
	result := readAISettings(s, nil, tools.SettingsArgs{Query: "terminal_font_size"}, true, nil, &s.ai.settings, false)
	if !strings.Contains(result.Text, `"total":1`) || !strings.Contains(result.Text, `"current":19`) || !strings.Contains(result.Text, `"default":`) || !strings.Contains(result.Text, `"writable":true`) {
		t.Fatal(result.Text)
	}
	for _, id := range []string{"mcp_token", "ai_instructions", "default_ssh_username", "x11_allowed_hosts"} {
		if seen[id] || !strings.Contains(readAISettings(s, nil, tools.SettingsArgs{Query: id}, false, nil, &s.ai.settings, false).Text, `"total":0`) {
			t.Errorf("private preference exposed: %s", id)
		}
	}
	saved := savedState{TerminalFontSize: 17}
	result = readAISettings(s, nil, tools.SettingsArgs{Query: "terminal_font_size"}, false, &saved, &s.ai.settings, false)
	if !strings.Contains(result.Text, `"current":17`) {
		t.Fatal(result.Text)
	}
}

func TestAISettingsHintsFollowLiveValues(t *testing.T) {
	s, _ := assistantTestSession(t, &scriptedModel{})
	m := s.messages.AISettings
	live := defaultAISettings()
	check := func(id string, want any, hint string) {
		t.Helper()
		result := readAISettings(s, nil, tools.SettingsArgs{Query: id}, true, nil, &live, false)
		var page struct {
			Results []struct {
				Current     any
				Description string
			}
		}
		if err := json.Unmarshal(result.Structured, &page); err != nil || len(page.Results) != 1 ||
			page.Results[0].Current != want || page.Results[0].Description != hint {
			t.Fatalf("%s: expected %v and hint %q, got %s", id, want, hint, result.Text)
		}
	}
	for _, tc := range []struct {
		mode        gate.Mode
		value, hint string
	}{
		{gate.ModeObserve, "observe", ""},
		{gate.ModeAsk, "ask", m.MCPModeDesc},
		{gate.ModeAllowAll, "allow-all", ""},
	} {
		live.mcpMode = tc.mode
		check("mcp_mode", tc.value, tc.hint)
		check("agent_mode", "observe", "")
	}
	live.agentMode = gate.ModeAsk
	check("agent_mode", "ask", m.AgentModeDesc)
	live.agentMode = gate.ModeAllowAll
	check("agent_mode", "allow-all", "")
	live.contextLines = 0
	check("ai_context_lines", float64(0), m.ContextOffHint)
	live.contextLines = 60
	check("ai_context_lines", float64(60), "")
}

func TestAISettingsAnimationsOffCompatibility(t *testing.T) {
	s, _ := assistantTestSession(t, &scriptedModel{})
	s.animationsOff = false
	s.pristine.AnimationsOff = true
	for _, lang := range []i18n.Language{i18n.English, i18n.Chinese, i18n.TraditionalChinese, i18n.Russian} {
		s.language = lang
		s.messages = i18n.For(lang)
		for _, query := range []string{"animations_off", s.messages.SettingsAnimations, s.messages.SettingsAnimationsOff, "reduce motion"} {
			result := readAISettings(s, nil, tools.SettingsArgs{Query: query}, true, nil, &s.ai.settings, false)
			var page struct {
				Results []struct {
					ID, Title        string
					Path             []string
					Current, Default any
				}
			}
			if err := json.Unmarshal(result.Structured, &page); err != nil {
				t.Fatal(err)
			}
			// "reduce motion" also matches cursor smoothing in English.
			matches := 0
			for _, got := range page.Results {
				if got.ID != "animations_off" {
					continue
				}
				matches++
				if len(got.Path) == 0 || got.Path[len(got.Path)-1] != s.messages.SettingsAnimations {
					t.Fatalf("query %q: unexpected UI path %v", query, got.Path)
				}
				if got.Title != s.messages.SettingsAnimationsOff || got.Current != false || got.Default != true {
					t.Fatalf("query %q: %+v", query, got)
				}
			}
			if matches != 1 {
				t.Fatalf("query %q: got %d results for animations_off", query, matches)
			}
		}
	}

	// Existing callers send true to disable animations and false to enable them.
	for _, off := range []bool{true, false} {
		row, err := checkedPreference(s, tools.SettingsArgs{ID: "animations_off", Expected: !off})
		if err != nil {
			t.Fatal(err)
		}
		if off {
			m := s.messages.AIPanel
			want := "[" + s.messages.SettingsAnimations + "]\n" + fmt.Sprintf(m.SettingsChangeFmt, m.SettingsOn, m.SettingsOff)
			if summary := preferenceSummary(s, row, off); !strings.HasSuffix(summary, want) {
				t.Fatalf("approval does not match the visible toggle: %s", summary)
			}
		}
		result, approved := applyRoundTripSetting(t, s, row, off, true)
		if !approved || result.IsError || s.animationsOff != off {
			t.Fatalf("write animations_off=%v: state=%v, result=%s", off, s.animationsOff, result.Text)
		}
		if _, err := checkedPreference(s, tools.SettingsArgs{ID: "animations_off", Expected: off}); err != nil {
			t.Fatalf("read back animations_off=%v: %v", off, err)
		}
	}
}

// TestAISettingsWrites exercises typed changes and permission edits with a private test store.
func TestAISettingsWrites(t *testing.T) {
	s, _ := assistantTestSession(t, &scriptedModel{})
	hub := &AIHub{mode: gate.ModeAllowAll, calls: context.Background(), windows: []*hubWindow{{state: s}}}
	for _, tc := range []struct {
		id     string
		target any
	}{
		{"ai_auto_run", aiChoiceKey(aiRiskChoices[2])},
		{"ai_redact", false},
		{"agent_mode", aiChoiceKey(gate.ModeAllowAll)},
		{"agent_host_mode", aiChoiceKey(agentHostModeAll)},
		{"terminal_font_size", 16},
		{"terminal_bell", s.terminalBellOff},
		{"connection_keepalive_seconds", 60},
		{"shortcut_copy", "Ctrl+Shift+F9"},
		{"sidebar_hidden", []string{sidebarPages[1].page.key()}},
	} {
		t.Run(tc.id, func(t *testing.T) {
			var row aiPreference
			for _, item := range publicPreferences(s, &s.pristine, false, s.ai.settings) {
				if item.id == tc.id {
					row = item
					break
				}
			}
			if row.id == "" {
				t.Fatal("missing ID")
			}
			if sameSettingValue(row.current, settingWireValue(tc.target)) {
				t.Fatalf("target already set: %v", row.current)
			}
			raw, err := json.Marshal(map[string]any{"id": tc.id, "value": tc.target, "expected_current": row.current})
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan gate.Result, 1)
			go func() { done <- hub.dispatch(t.Context(), tools.NameSettingsSet, raw) }()
			pumpUntil(t, s, "approval", func() bool { return len(s.ai.approvals) > 0 || len(done) > 0 })
			if len(done) != 0 {
				t.Fatalf("missing approval: %s", (<-done).Text)
			}
			if len(s.ai.approvals) != 1 {
				t.Fatal("expected one approval")
			}
			if _, err := checkedPreference(s, tools.SettingsArgs{ID: row.id, Expected: settingWireValue(row.current)}); err != nil {
				t.Fatal("mutated before approval")
			}
			s.aiAnswerApproval(true)
			pumpUntil(t, s, "save", func() bool { return len(done) > 0 })
			result := <-done
			if result.IsError || !strings.Contains(result.Text, `"status":"saved"`) {
				t.Fatal(result.Text)
			}
		})
	}

	saved, _, err := newHeadlessHosts(s.options.StatePath).load(false)
	if err != nil || saved.TerminalFontSize != 16 || agentHostModeFromSaved(saved.AgentHostMode) != agentHostModeAll {
		t.Fatalf("window preferences did not persist: %v", err)
	}
	s.reloadAISettings()
	a := s.ai.settings
	if a.autoUpTo != aiRiskChoices[2] || a.redact || a.agentMode != gate.ModeAllowAll {
		t.Error("AI permissions did not persist")
	}
}

// TestAISettingsCoverage makes sure every public row has a write path and rejects unknown IDs.
func TestAISettingsCoverage(t *testing.T) {
	s, _ := assistantTestSession(t, &scriptedModel{})
	// Supply dependencies without invoking any operating-system or sync action.
	originalMode := s.appearanceMode
	s.appearanceMode = appearanceCustom
	s.bg.set = true
	s.sync.url = "https://example.invalid"
	defer func() { s.appearanceMode = originalMode; s.bg.set = false; s.sync.url = "" }()
	for _, row := range publicPreferences(s, &s.pristine, false, s.ai.settings) {
		v := settingWireValue(row.current)
		if apply, err := preparePreference(s, row, v, context.Background()); err != nil || apply == nil {
			t.Errorf("%s has no valid write path: %v", row.id, err)
		}
		if row.id == "terminal_font_size" {
			for _, value := range []any{"16", true, float64(500), 16.5} {
				if _, err := preparePreference(s, row, value, context.Background()); err == nil {
					t.Fatalf("accepted %v", value)
				}
			}
		}
	}
	if _, err := checkedPreference(s, tools.SettingsArgs{ID: "mcp_token"}); err == nil {
		t.Fatal("private setting accepted")
	}
}
