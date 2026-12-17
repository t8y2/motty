package workbench

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/vivaui/viva/app"
	"motty/internal/trigger"
	"motty/internal/vault"
)

func (state *State) importTriggers() {
	m := state.messages.Triggers
	paths, err := state.options.OpenFiles(app.OpenFileOptions{Title: m.Import,
		Filters: []app.FileFilter{{Name: "iTerm2 triggers", Pattern: "*.it2triggers"}, {Name: "JSON", Pattern: "*.json"}}})
	if errors.Is(err, app.ErrCanceled) || err == nil && len(paths) == 0 {
		return
	}
	if err != nil {
		state.showActionFailure(m.Import, err, state.messages.ActionFeedback.FilePickerFailed)
		return
	}
	data, tooLarge, err := readHighlightRules(paths[0])
	if err != nil {
		state.showFileReadFailure(m.Import, err, state.messages.ActionFeedback.ReadFailed)
		return
	}
	if tooLarge {
		state.showActionWarning(m.Import, state.messages.Tools.HighlightImportTooLarge)
		return
	}
	entries, skipped, err := trigger.ParseFile(data)
	if err != nil {
		state.showActionWarning(m.Import, m.ImportInvalid)
		return
	}
	rules := slices.Clone(state.triggers.rules)
	var changes []vault.Change
	for _, entry := range entries {
		if len(rules) >= trigger.MaxRules {
			skipped++
			continue
		}
		rule := entry.Rule
		rule.Name = cleanSnippetText(rule.Name, maxAutofillName)
		var raw [16]byte
		if _, err := rand.Read(raw[:]); err != nil {
			state.showActionFailure(m.Import, err, m.ImportInvalid)
			return
		}
		rule.ID = "t" + hex.EncodeToString(raw[:])
		rules = append(rules, rule)
		if rule.Kind().NeedsParameter() {
			changes = append(changes, vault.Change{Name: triggerSecretName(rule), Value: entry.Text})
		}
	}
	imported := len(rules) - len(state.triggers.rules)
	if imported > 0 {
		if err := state.commitTriggerRules(rules, changes); err != nil {
			state.showActionFailure(m.Import, err, m.ImportInvalid)
			return
		}
	}
	message := fmt.Sprintf(m.ImportResultFmt, imported, skipped)
	if skipped > 0 {
		state.showActionWarning(m.Import, message+" "+m.ImportInvalid)
	} else {
		state.showActionInfo(m.Import, message)
	}
}

func (state *State) exportTriggers() {
	m := state.messages.Triggers
	var entries []trigger.FileRule
	for index, rule := range state.triggers.rules {
		if !state.ruleManager.selected[index] {
			continue
		}
		value := ""
		if rule.Kind().NeedsParameter() {
			var result vaultResult
			value, result = state.vaultSecret(triggerSecretName(rule))
			if result != vaultFound {
				state.showActionWarning(m.Export, fmt.Sprintf(m.FailedFmt, rule.Name))
				return
			}
		}
		entries = append(entries, trigger.ExportRule(rule, value))
	}
	if len(entries) == 0 {
		return
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		state.showFileSaveFailure(m.Export, err)
		return
	}
	path, err := state.options.SaveFile(app.SaveFileOptions{Title: m.Export, SuggestedName: "motty.it2triggers", DefaultExtension: "it2triggers",
		Filters: []app.FileFilter{{Name: "iTerm2 triggers", Pattern: "*.it2triggers"}}})
	if errors.Is(err, app.ErrCanceled) || err == nil && path == "" {
		return
	}
	if err != nil {
		state.showActionFailure(m.Export, err, state.messages.ActionFeedback.FilePickerFailed)
		return
	}
	if err := writePrivateAtomic(path, append(data, '\n')); err != nil {
		state.showFileSaveFailure(m.Export, err)
		return
	}
	state.showActionInfo(m.Export, fmt.Sprintf(m.ExportResultFmt, len(entries)))
}
