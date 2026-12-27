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

const maxTriggerImportBytes = 2 << 20

func (state *State) importTriggers() {
	m := state.messages.Triggers
	state.pickFileContentLimited(app.OpenFileOptions{Title: m.Import,
		Filters: []app.FileFilter{{Name: state.noteText("iTerm2 triggers", "iTerm2 触发器", "Триггеры iTerm2"), Pattern: "*.it2triggers"}, {Name: "JSON", Pattern: "*.json"}}},
		maxTriggerImportBytes, func(_ string, data []byte, tooLarge bool, err error) {
			switch {
			case errors.Is(err, app.ErrCanceled):
				return
			case isPickedFileReadError(err):
				state.showFileReadFailure(m.Import, err, state.messages.ActionFeedback.ReadFailed)
				return
			case err != nil:
				state.showActionFailure(m.Import, err, state.messages.ActionFeedback.FilePickerFailed)
				return
			case tooLarge:
				state.showActionWarning(m.Import, state.messages.Tools.HighlightImportTooLarge)
				return
			}
			state.importTriggerContent(data)
		})
}

func (state *State) importTriggerContent(data []byte) {
	m := state.messages.Triggers
	entries, skipped, err := trigger.ParseFile(data)
	if err != nil {
		state.showActionWarning(m.Import, m.ImportInvalid)
		return
	}
	rules := slices.Clone(state.triggers.rules)
	needsReview := false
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
		if rule.Kind().RequiresImportReview() {
			needsReview = true
		}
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
	if needsReview {
		message = m.ImportReview + " " + message
	}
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
	state.saveFileContent(app.SaveFileOptions{Title: m.Export, SuggestedName: "motty.it2triggers", DefaultExtension: "it2triggers",
		Filters: []app.FileFilter{{Name: state.noteText("iTerm2 triggers", "iTerm2 触发器", "Триггеры iTerm2"), Pattern: "*.it2triggers"}}}, append(data, '\n'), func(name string, err error) {
		if err != nil {
			state.showFileSaveFailure(m.Export, err)
			return
		}
		if name == "" {
			return
		}
		state.showActionInfo(m.Export, fmt.Sprintf(m.ExportResultFmt, len(entries)))
	})
}
