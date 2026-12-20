package workbench

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/configstore"
	"motty/internal/trigger"
	"motty/internal/vault"
)

var triggerHits = tree.Feature("output-triggers")
var (
	hitSettingsTriggerManage = tree.ID(triggerHits, "manage")
	hitTriggerName           = tree.ID(triggerHits, "name")
	hitTriggerAction         = tree.ID(triggerHits, "action")
	hitTriggerPattern        = tree.ID(triggerHits, "pattern")
	hitTriggerText           = tree.ID(triggerHits, "text")
	hitTriggerScope          = tree.ID(triggerHits, "scope")
	hitTriggerDelay          = tree.ID(triggerHits, "delay")
	hitTriggerInstant        = tree.ID(triggerHits, "instant")
	hitTriggerOnce           = tree.ID(triggerHits, "once")
	hitTriggerEnter          = tree.ID(triggerHits, "enter")
	hitTriggerEnabled        = tree.ID(triggerHits, "enabled")
	hitTriggerSave           = tree.ID(triggerHits, "save")
	hitTriggerCancel         = tree.ID(triggerHits, "cancel")
)

type triggerUI struct {
	rules                             []*trigger.Rule
	armed                             bool
	editing                           *trigger.Rule
	name, pattern, send, scope, delay text.Editor
	fields                            [5]dialogField
	instant, once, enter, enabled     bool
	err                               string
	textSaved                         bool
	action                            trigger.Action
	actionField                       ui.FormFieldState
	alerts                            []triggerAlert
	alert                             triggerAlert
	commands                          triggerCommands
}

func triggerSecretName(rule *trigger.Rule) string { return "trigger:" + rule.ID }

func (state *State) refreshTriggersArmed() {
	state.triggers.armed = false
	for _, rule := range state.triggers.rules {
		state.triggers.armed = state.triggers.armed || rule.Enabled
	}
}

func (state *State) savedTriggers() []*trigger.Rule {
	// Snapshot copies keep edits and restore compilation from mutating an older
	// snapshot. Text lives in the vault and never reaches the settings records.
	var rules []*trigger.Rule
	for index, rule := range state.triggers.rules {
		copy := *rule
		copy.Order = index
		copy.Scope = slices.Clone(rule.Scope)
		rules = append(rules, &copy)
	}
	return rules
}

func (state *State) restoreTriggers(saved savedState) {
	previous := state.triggers.rules
	state.triggers.rules = nil
	seen := make(map[string]bool)
	entries := slices.Clone(saved.Triggers)
	slices.SortStableFunc(entries, func(left, right *trigger.Rule) int {
		if left == right {
			return 0
		}
		if left == nil {
			return 1
		}
		if right == nil {
			return -1
		}
		return cmp.Compare(left.Order, right.Order)
	})
	for _, entry := range entries {
		if entry == nil {
			continue
		}
		rule := *entry
		rule.Name = cleanSnippetText(rule.Name, maxAutofillName)
		rule.Scope = slices.Clone(rule.Scope)
		if rule.ID == "" || rule.Name == "" || seen[rule.ID] || len(state.triggers.rules) >= trigger.MaxRules || rule.Compile() != nil {
			continue
		}
		seen[rule.ID] = true
		current := &rule
		for _, existing := range previous {
			if existing.SameConfig(current) {
				current = existing
				break
			}
		}
		state.triggers.rules = append(state.triggers.rules, current)
	}
	state.refreshTriggersArmed()
}

func (state *State) paintTriggerSettings(page *settingsPage) {
	m := state.messages.Triggers
	page.group("trigger", m.Group, func() {
		page.actionRow(m.Group, m.Description, false,
			components.ButtonAction{ID: hitSettingsTriggerManage, Label: state.messages.RuleManagement.Manage, Variant: components.ButtonDefault})
	})
}

func (state *State) openTriggerDialog(rule *trigger.Rule) {
	form := &state.triggers
	form.editing = rule
	form.name, form.pattern, form.send, form.scope, form.delay = text.Editor{}, text.Editor{}, text.Editor{}, text.Editor{}, text.Editor{}
	form.fields = [5]dialogField{}
	form.action = trigger.SendText
	form.instant, form.once, form.enter, form.enabled = false, true, true, false
	form.err, form.textSaved = "", rule != nil && rule.Kind().NeedsParameter()
	delay := 0
	if rule != nil {
		form.action = rule.Kind()
		form.name.Insert(rule.Name)
		form.pattern.Insert(rule.Pattern)
		form.scope.Insert(strings.Join(rule.Scope, ", "))
		form.instant, form.once, form.enter, form.enabled = rule.Instant, rule.Once, rule.Enter, rule.Enabled
		delay = rule.DelayMS
		if rule.Kind().NeedsParameter() {
			if value, result := state.vaultSecret(triggerSecretName(rule)); result == vaultFound {
				form.send.Insert(value)
			}
		}
	}
	form.delay.Insert(strconv.Itoa(delay))
	state.modal = modalTriggerRule
}

func (state *State) clickTriggerDialog(id gfx.ID) {
	form := &state.triggers
	switch id {
	case hitTriggerSave:
		state.submitTriggerRule()
	case hitTriggerCancel:
		state.closeModal()
	case hitTriggerInstant:
		form.instant = !form.instant
	case hitTriggerOnce:
		form.once = !form.once
	case hitTriggerEnter:
		form.enter = !form.enter
	case hitTriggerEnabled:
		form.enabled = !form.enabled
	}
}

func (state *State) submitTriggerRule() {
	form, m := &state.triggers, state.messages.Triggers
	name := cleanSnippetText(form.name.String(), maxAutofillName)
	if name == "" {
		form.err = state.messages.Autofill.ErrorName
		return
	}
	delay, err := 0, error(nil)
	if form.action != trigger.StopProcessing {
		delay, err = strconv.Atoi(strings.TrimSpace(form.delay.String()))
	}
	if err != nil || delay < 0 || delay > 60000 {
		form.err = m.ErrorDelay
		return
	}
	scope, unknown := state.parseAutofillScope(form.scope.String())
	if unknown != "" {
		form.err = fmt.Sprintf(state.messages.Autofill.ErrorScopeFmt, unknown)
		return
	}
	rule := &trigger.Rule{Name: name, Pattern: form.pattern.String(), Action: form.action, DelayMS: delay, Scope: scope,
		Enabled: form.enabled, Instant: form.instant, Once: form.once, Enter: form.enter}
	if rule.Kind() != trigger.SendText {
		rule.Enter = false
	}
	if rule.Kind() == trigger.StopProcessing {
		rule.DelayMS, rule.Once = 0, false
	}
	if err := rule.Compile(); err != nil {
		form.err = fmt.Sprintf(m.ErrorPatternFmt, err)
		return
	}
	if form.editing == nil && len(form.rules) >= trigger.MaxRules {
		form.err = state.messages.Autofill.ErrorTooMany
		return
	}
	value := form.send.String()
	keep := value == "" && form.textSaved && form.editing != nil && form.editing.Kind() == rule.Kind()
	if !keep {
		if err := trigger.ValidateParameter(rule.Kind(), value); err != nil {
			form.err = fmt.Sprintf(m.ErrorParameterFmt, err)
			return
		}
	}
	rules := slices.Clone(form.rules)
	if form.editing != nil {
		index := slices.Index(rules, form.editing)
		if index < 0 {
			form.err = fmt.Sprintf(m.FailedFmt, form.editing.Name)
			return
		}
		rule.ID = form.editing.ID
		rules[index] = rule
	} else {
		var raw [16]byte
		if _, err := rand.Read(raw[:]); err != nil {
			form.err = err.Error()
			return
		}
		rule.ID = "t" + hex.EncodeToString(raw[:])
		rules = append(rules, rule)
	}
	var changes []vault.Change
	if rule.Kind().NeedsParameter() && value != "" {
		changes = append(changes, vault.Change{Name: triggerSecretName(rule), Value: value})
	} else if !rule.Kind().NeedsParameter() && form.editing != nil && form.editing.Kind().NeedsParameter() {
		changes = append(changes, vault.Change{Name: triggerSecretName(rule), Delete: true})
	}
	if err := state.commitTriggerRules(rules, changes); err != nil {
		form.err = fmt.Sprintf(state.messages.Autofill.ErrorVaultFmt, state.vaultErrorText(err))
		return
	}
	state.closeModal()
}

// commitTriggerRules commits text and configuration together so a rejected
// shared-store save cannot replace the payload of an existing enabled rule.
func (state *State) commitTriggerRules(rules []*trigger.Rule, changes []vault.Change) error {
	previous, previousSaved := state.triggers.rules, state.lastSaved
	state.triggers.rules = rules
	commit := func() error { return state.saveWithResultModeRecovery(false, false, false) }
	var err error
	if len(changes) == 0 {
		err = commit()
	} else if state.secrets.vault == nil {
		err = vault.ErrUnavailable
	} else {
		if err = state.secrets.vault.Prepare(); err == nil {
			err = state.secrets.vault.ApplyWithCommit(changes, commit)
		}
	}
	if err != nil {
		state.triggers.rules = previous
		if errors.Is(err, configstore.ErrConflict) {
			err = errors.Join(err, state.refreshShared())
		}
		return err
	}
	state.refreshTriggersArmed()
	state.configurationSaved(changedSavedFields(previousSaved, state.lastSaved), true, true)
	state.sshSyncFlush()
	return nil
}

func (state *State) toggleTriggerRule(index int) {
	if index < 0 || index >= len(state.triggers.rules) {
		return
	}
	rules := slices.Clone(state.triggers.rules)
	rule := *rules[index]
	rule.Enabled = !rule.Enabled
	rules[index] = &rule
	if err := state.commitTriggerRules(rules, nil); err != nil {
		state.status = fmt.Sprintf(state.messages.StatusSaveFailedFmt, err)
	}
}

func (state *State) declareTriggerDialog() {
	form, m, a := &state.triggers, state.messages.Triggers, state.messages.Autofill
	title := m.Add
	if form.editing != nil {
		title = m.Edit
	}
	row := dialogRowHeight(ui.PageTheme())
	body := 4*row + 76 + 2*dialogCheckRowHeight // name, pattern, action, scope; help; instant and enabled
	if form.action.NeedsParameter() {
		body += 124 + 76
	}
	if form.action != trigger.StopProcessing {
		body += row + dialogCheckRowHeight
	}
	if form.action == trigger.SendText {
		body += dialogCheckRowHeight
	}
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), dialogViewport(), 680, "", withError(body, form.err))
	dialog := ui.Dialog(ui.DialogSpec{Title: title, Width: 680, Height: height, Layer: dialogLayer,
		Scope: dialogScope, CloseID: hitTriggerCancel, InitialFocusID: hitTriggerName})
	dialog.Body(func() {
		ui.Scroll().Fill().Scrollbars().PadRight(12).Children(func() {
			ui.Column().FillWidth().Children(func() {
				form.fields[0].declare(state, &form.name, dialogFieldSpec{ID: hitTriggerName, Label: a.Name, Height: row})
				form.fields[1].declare(state, &form.pattern, dialogFieldSpec{ID: hitTriggerPattern, Label: m.Pattern, Placeholder: `^Last login:`, Height: row})
				ui.FormField(&form.actionField, m.Action).FillWidth().Height(row).Children(func() {
					if ui.Select(&form.action, trigger.Actions(), state.triggerActionName, ui.WithID(hitTriggerAction)).Label(m.Action).FillWidth().Changed() {
						form.err = ""
						if form.editing == nil {
							form.once = form.action == trigger.SendText || form.action == trigger.RunCommand
						}
					}
				})
				ui.Wrap(state.triggerActionHint(form.action)).FontSize(metrics.FontSizeS).Color(state.pal.muted).LineHeight(18).MarginBottom(10)
				placeholder := ""
				if form.textSaved {
					placeholder = m.TextHint
				}
				if form.action.NeedsParameter() {
					label := m.Parameter
					if form.action == trigger.SendText {
						label = m.Text
					}
					form.fields[2].declare(state, &form.send, dialogFieldSpec{ID: hitTriggerText, Label: label, Placeholder: placeholder, Multiline: true, Height: 124})
					ui.Wrap(m.Escapes).FontSize(metrics.FontSizeS).Color(state.pal.muted).LineHeight(18).MarginBottom(10)
				}
				form.fields[3].declare(state, &form.scope, dialogFieldSpec{ID: hitTriggerScope, Label: a.Scope, Placeholder: a.ScopePlaceholder, Height: row})
				if form.action != trigger.StopProcessing {
					form.fields[4].declare(state, &form.delay, dialogFieldSpec{ID: hitTriggerDelay, Label: m.Delay, Height: row})
				}
				if form.action == trigger.SendText {
					state.declareDialogCheck(hitTriggerEnter, a.Enter, form.enter, 4, 0)
				}
				state.declareDialogCheck(hitTriggerInstant, m.Instant, form.instant, 4, 0)
				if form.action != trigger.StopProcessing {
					state.declareDialogCheck(hitTriggerOnce, m.Once, form.once, 4, 0)
				}
				state.declareDialogCheck(hitTriggerEnabled, a.Enabled, form.enabled, 4, 0)
				if form.err != "" {
					ui.Wrap(form.err).FontSize(metrics.FontSizeS).Color(state.pal.danger).LineHeight(18)
				}
			})
		})
	})
	dialog.Footer(func() {
		state.dialogActionFooter(components.ButtonAction{ID: hitTriggerCancel, Label: state.messages.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitTriggerSave, Label: a.Save, Variant: components.ButtonPrimary})
	})
}
