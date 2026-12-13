package workbench

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/vivaui/viva/app"
	"motty/internal/highlight"
)

// highlightFileRule is the exchange format, independent of the saved settings.
// JSON preserves names and literal patterns, including pipes and line breaks,
// without changing the existing pattern | color text format.
type highlightFileRule struct {
	Name          string `json:"name,omitempty"`
	Pattern       string `json:"pattern"`
	Color         string `json:"color"`
	Regex         bool   `json:"regex,omitempty"`
	CaseSensitive bool   `json:"case_sensitive,omitempty"`
	Off           bool   `json:"off,omitempty"`
}

func parseHighlightRulesFile(data []byte, jsonFormat bool) (rules []highlightRule, skipped int, err error) {
	if !jsonFormat {
		parsed, skipped := highlight.ParseRules(string(data))
		for _, rule := range parsed {
			rules = append(rules, highlightRule{
				Pattern: rule.Pattern, Regex: rule.Regex, CaseSensitive: rule.CaseSensitive, Color: rule.Color,
			})
		}
		return rules, skipped, nil
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	var entries []json.RawMessage
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, 0, err
	}
	if entries == nil {
		return nil, 0, errors.New("highlight rules must be a JSON array")
	}
	for _, raw := range entries {
		var entry highlightFileRule
		if err := json.Unmarshal(raw, &entry); err != nil {
			skipped++
			continue
		}
		rule := highlightRule{
			Name: cleanHighlightName(entry.Name), Pattern: entry.Pattern, Color: highlight.ColorFromName(entry.Color),
			Regex: entry.Regex, CaseSensitive: entry.CaseSensitive, Off: entry.Off,
		}
		if highlight.Validate(rule.compiled()) != nil {
			skipped++
			continue
		}
		rules = append(rules, rule)
	}
	return rules, skipped, nil
}

// exportHighlightRules shares the user's rules in their priority order. Presets
// stay with the application rather than becoming duplicate custom rules on import.
func (state *State) exportHighlightRules() {
	m := state.messages.Tools
	title := m.HighlightExportPickerTitle
	entries := make([]highlightFileRule, 0, state.customHighlightCount())
	for _, rule := range state.highlighting.rules {
		if rule.Preset != "" {
			continue
		}
		entries = append(entries, highlightFileRule{
			Name: rule.Name, Pattern: rule.Pattern, Color: rule.Color.Name(),
			Regex: rule.Regex, CaseSensitive: rule.CaseSensitive, Off: rule.Off,
		})
	}
	if len(entries) == 0 {
		state.showActionInfo(title, m.HighlightExportNothing)
		return
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		state.showFileSaveFailure(title, err)
		return
	}
	data = append(data, '\n')
	path, err := state.options.SaveFile(app.SaveFileOptions{
		Title: title, SuggestedName: "motty-highlight-rules.json", DefaultExtension: "json",
		Filters: []app.FileFilter{{Name: "Highlight rules (JSON)", Pattern: "*.json"}},
	})
	if errors.Is(err, app.ErrCanceled) || err == nil && path == "" {
		return
	}
	if err != nil {
		state.showActionFailure(title, err, state.messages.ActionFeedback.FilePickerFailed)
		return
	}
	if err := writePrivateAtomic(path, data); err != nil {
		state.showFileSaveFailure(title, err)
		return
	}
	state.showActionInfo(title, fmt.Sprintf(m.HighlightExportResultFmt, len(entries)))
}
