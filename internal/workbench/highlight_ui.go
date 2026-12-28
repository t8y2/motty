package workbench

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp/syntax"
	"slices"
	"strings"
	"unicode/utf8"

	"motty/internal/highlight"
	"motty/internal/workbench/icons"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

// Keyword highlighting. The highlight package finds the words; this file keeps
// the rules, the dialog that adds or edits one and the settings group that
// leads to their list. The shipped rules (presets) and the user's own are one
// ordered list: where two rules match the same text, the earlier one colors it.

// highlightRule is a rule of the list: one of the user's, or a preset as the
// user left it.
type highlightRule struct {
	// Name is what the list calls the rule. Empty names it by its pattern, or a
	// preset by the name it ships with.
	Name          string
	Pattern       string
	Regex         bool
	CaseSensitive bool
	Color         highlight.Color
	// Off keeps the rule in its place without coloring anything.
	Off bool
	// Preset is the ID of the shipped rule this is, empty for one of the user's.
	// A preset is turned off rather than deleted, and its pattern stays the
	// shipped one, which a later version may improve, until the user edits it.
	Preset string
}

// sameMatch reports whether two rules find the same text the same way: a
// second such rule of the user's would never color anything, and the saved
// file names a rule of the user's by exactly these.
func (rule highlightRule) sameMatch(other highlightRule) bool {
	return rule.Pattern == other.Pattern && rule.Regex == other.Regex && rule.CaseSensitive == other.CaseSensitive
}

// presetHighlightRule is a preset as it ships.
func presetHighlightRule(preset highlight.Preset) highlightRule {
	return highlightRule{
		Pattern: preset.Rule.Pattern, Regex: preset.Rule.Regex, CaseSensitive: preset.Rule.CaseSensitive,
		Color: preset.Rule.Color, Preset: preset.ID,
	}
}

// defaultHighlightRules are the presets in their shipped order: the list of a
// computer where nothing was changed.
func defaultHighlightRules() []highlightRule {
	presets := highlight.Presets()
	rules := make([]highlightRule, len(presets))
	for index, preset := range presets {
		rules[index] = presetHighlightRule(preset)
	}
	return rules
}

// patternEdited reports whether a preset's pattern is no longer the shipped one.
// An unedited preset is compiled from the package's own rule, which carries the
// matcher that avoids regular expressions.
func (rule highlightRule) patternEdited(preset highlight.Preset) bool {
	return !rule.sameMatch(presetHighlightRule(preset))
}

// compiled is the rule the highlight package runs for this one.
func (rule highlightRule) compiled() highlight.Rule {
	if preset, ok := highlight.PresetByID(rule.Preset); ok && !rule.patternEdited(preset) {
		shipped := preset.Rule
		shipped.Color = rule.Color
		return shipped
	}
	return highlight.Rule{Pattern: rule.Pattern, Regex: rule.Regex, CaseSensitive: rule.CaseSensitive, Color: rule.Color}
}

// maxCustomHighlightRules leaves room for the presets under the package's own
// limit.
var maxCustomHighlightRules = highlight.MaxRules - len(highlight.Presets())

// highlightUiHits is the place of the controls this file paints.
var highlightUiHits = tree.Feature("highlight-ui")

var (
	hitSettingsHighlightToggle = tree.ID(highlightUiHits, "settings-highlight")
	hitHighlightName           = tree.ID(highlightUiHits, "highlight-name")
	hitHighlightPattern        = tree.ID(highlightUiHits, "highlight-pattern")
	hitHighlightRegex          = tree.ID(highlightUiHits, "highlight-regex")
	hitHighlightCase           = tree.ID(highlightUiHits, "highlight-case")
	hitHighlightSubmit         = tree.ID(highlightUiHits, "highlight-submit")
	hitHighlightCancel         = tree.ID(highlightUiHits, "highlight-cancel")
	hitHighlightClose          = tree.ID(highlightUiHits, "highlight-close")
	hitHighlightReset          = tree.ID(highlightUiHits, "highlight-reset")
)

var (
	hitHighlightColorList   = tree.Sub(highlightUiHits, tree.Name("highlight-color")) // + index into highlight.Colors()
	hitHighlightCustomColor = tree.ID(highlightUiHits, "highlight-custom-color")
)

// highlightUI is the state of the rules and of the dialog that adds or edits
// one.
type highlightUI struct {
	off   bool // zero value: the rules color the terminal
	rules []highlightRule

	name                 text.Editor
	pattern              text.Editor
	regex, folded        bool // folded: match case
	color                highlight.Color
	colorPicker          ui.ColorPickerState
	colorValue           gfx.Color
	dialogError          string
	dialogErrorSelection ui.TextSelectionState // what the user selected of dialogError, to copy it
	editing              int
	editRule             highlightRule
	isEditing            bool

	// nameForm, nameText, patternForm and patternText are the fields' rows and
	// texts, bound to name and pattern.
	nameForm    ui.FormFieldState
	nameText    ui.Field
	patternForm ui.FormFieldState
	patternText ui.Field
	fieldsBound bool
}

// recompileHighlights rebuilds the compiled rules after any change to them, and
// with them the terminal's look, so every line is painted again.
func (state *State) recompileHighlights() {
	var rules []highlight.Rule
	if !state.highlighting.off {
		rules = make([]highlight.Rule, 0, len(state.highlighting.rules))
		for _, rule := range state.highlighting.rules {
			if !rule.Off {
				rules = append(rules, rule.compiled())
			}
		}
	}
	state.highlights = highlight.Compile(rules)
	state.rebuildTerminalLook()
}

func (state *State) setHighlighting(on bool) bool {
	if state.highlighting.off == !on {
		return false
	}
	state.highlighting.off = !on
	state.recompileHighlights()
	return true
}

// customHighlightCount is how many of the rules are the user's own.
func (state *State) customHighlightCount() int {
	count := 0
	for _, rule := range state.highlighting.rules {
		if rule.Preset == "" {
			count++
		}
	}
	return count
}

// addCustomHighlight puts a new rule of the user's above the first preset: a
// rule just written takes effect over the shipped ones, and the user's rules
// keep the order they were written in.
func (state *State) addCustomHighlight(rule highlightRule) {
	rules := state.highlighting.rules
	at := len(rules)
	for index, existing := range rules {
		if existing.Preset != "" {
			at = index
			break
		}
	}
	state.highlighting.rules = slices.Insert(rules, at, rule)
}

// highlightRuleName is the name the list shows for a rule.
func (state *State) highlightRuleName(rule highlightRule) string {
	if rule.Name != "" {
		return rule.Name
	}
	if name := state.presetName(rule.Preset); name != "" {
		return name
	}
	return rule.Pattern
}

// presetName is the name a preset ships with, in the current language.
func (state *State) presetName(id string) string {
	m := state.messages.Tools
	switch id {
	case "prompt":
		return m.HighlightPresetPrompt
	case "url":
		return m.HighlightPresetURL
	case "error":
		return m.HighlightPresetError
	case "warning":
		return m.HighlightPresetWarning
	case "success":
		return m.HighlightPresetSuccess
	case "info":
		return m.HighlightPresetInfo
	case "debug":
		return m.HighlightPresetDebug
	case "trace":
		return m.HighlightPresetTrace
	case "ipv4":
		return m.HighlightPresetIPv4
	case "mac":
		return m.HighlightPresetMAC
	case "uuid":
		return m.HighlightPresetUUID
	case "datetime":
		return m.HighlightPresetDateTime
	}
	return ""
}

func (state *State) openHighlightDialog() {
	form := &state.highlighting
	form.isEditing = false
	form.editRule = highlightRule{}
	form.name = text.Editor{}
	form.pattern = text.Editor{}
	form.regex, form.folded = false, false
	form.color = highlight.Red
	form.colorPicker = ui.ColorPickerState{}
	form.colorValue = state.ruleColor(form.color)
	form.dialogError = ""
	state.modal = modalHighlightRule
}

func (state *State) openHighlightEdit(index int) {
	if index < 0 || index >= len(state.highlighting.rules) {
		return
	}
	state.openHighlightDialog()
	form := &state.highlighting
	rule := form.rules[index]
	form.editing, form.editRule, form.isEditing = index, rule, true
	state.fillHighlightForm(rule)
}

// fillHighlightForm puts a rule into the dialog's fields.
func (state *State) fillHighlightForm(rule highlightRule) {
	form := &state.highlighting
	form.name = text.Editor{}
	form.name.Insert(rule.Name)
	form.pattern = text.Editor{}
	form.pattern.Insert(rule.Pattern)
	form.regex, form.folded, form.color = rule.Regex, rule.CaseSensitive, rule.Color
	form.colorValue = state.ruleColor(rule.Color)
	form.colorPicker = ui.ColorPickerState{}
	form.dialogError = ""
}

// highlightFormRule is the rule the dialog's fields hold.
func (state *State) highlightFormRule() highlightRule {
	form := &state.highlighting
	rule := highlightRule{
		Name:    strings.TrimSpace(form.name.String()),
		Pattern: strings.TrimSpace(form.pattern.String()), Regex: form.regex, CaseSensitive: form.folded, Color: form.color,
	}
	if form.isEditing {
		rule.Off, rule.Preset = form.editRule.Off, form.editRule.Preset
	}
	return rule
}

// highlightFormShipped reports whether the dialog edits a preset and its fields
// hold what the preset ships with, which Restore defaults would put back.
func (state *State) highlightFormShipped() (preset bool, shipped bool) {
	form := &state.highlighting
	if !form.isEditing || form.editRule.Preset == "" {
		return false, false
	}
	found, ok := highlight.PresetByID(form.editRule.Preset)
	if !ok {
		return false, false
	}
	rule, original := state.highlightFormRule(), presetHighlightRule(found)
	return true, rule.Name == "" && rule.sameMatch(original) && rule.Color == original.Color
}

func (state *State) clickHighlightDialog(id gfx.ID) {
	form := &state.highlighting
	switch {
	case id == hitHighlightSubmit:
		state.submitHighlightRule()
	case id == hitHighlightCancel || id == hitHighlightClose:
		state.closeModal()
	case id == hitHighlightRegex:
		form.regex = !form.regex
		form.dialogError = ""
	case id == hitHighlightCase:
		form.folded = !form.folded
	case id == hitHighlightReset:
		if found, ok := highlight.PresetByID(form.editRule.Preset); ok && form.isEditing {
			state.fillHighlightForm(presetHighlightRule(found))
		}
	}
}

func (state *State) submitHighlightRule() {
	form, m := &state.highlighting, state.messages.Tools
	rule := state.highlightFormRule()
	if !form.isEditing && state.customHighlightCount() >= maxCustomHighlightRules {
		form.dialogError = m.HighlightErrorTooMany
		return
	}
	err := highlight.Validate(highlight.Rule{Pattern: rule.Pattern, Regex: rule.Regex, CaseSensitive: rule.CaseSensitive, Color: rule.Color})
	var syntaxError *syntax.Error
	switch {
	case err == nil:
	case errors.Is(err, highlight.ErrEmptyPattern) && rule.Pattern == "":
		form.dialogError = m.HighlightErrorEmpty
		return
	case errors.Is(err, highlight.ErrEmptyPattern):
		form.dialogError = m.HighlightErrorEverywhere
		return
	case errors.Is(err, highlight.ErrTooLong):
		form.dialogError = m.HighlightErrorTooLong
		return
	case errors.As(err, &syntaxError):
		form.dialogError = fmt.Sprintf(m.HighlightErrorInvalidFmt, syntaxError.Code)
		return
	default:
		form.dialogError = fmt.Sprintf(m.HighlightErrorInvalidFmt, err)
		return
	}
	if rule.Preset == "" {
		for index, existing := range form.rules {
			if existing.Preset == "" && existing.sameMatch(rule) && (!form.isEditing || index != form.editing) {
				form.dialogError = state.messages.RuleManagement.Duplicate
				return
			}
		}
	}
	if form.isEditing {
		if form.editing < 0 || form.editing >= len(form.rules) || form.rules[form.editing] != form.editRule {
			state.closeModal()
			return
		}
		form.rules[form.editing] = rule
	} else {
		state.addCustomHighlight(rule)
	}
	state.closeModal()
	state.recompileHighlights()
	state.save()
}

// toggleHighlightRule turns one rule on or off where it stands.
func (state *State) toggleHighlightRule(index int) {
	rules := state.highlighting.rules
	if index < 0 || index >= len(rules) {
		return
	}
	rules[index].Off = !rules[index].Off
	state.recompileHighlights()
	state.save()
}

// moveHighlightRules puts the rows before row to, as ListState.Reorder says,
// keeping their order and which of them are selected in the list.
func (state *State) moveHighlightRules(rows []int, to int) {
	rules := state.highlighting.rules
	if len(rows) == 0 || to < 0 || to > len(rules) {
		return
	}
	moving := make(map[int]bool, len(rows))
	for _, row := range rows {
		if row < 0 || row >= len(rules) {
			return
		}
		moving[row] = true
	}
	selected := state.ruleManager.selected
	type entry struct {
		rule     highlightRule
		selected bool
	}
	var moved, rest []entry
	insert := 0
	for index, rule := range rules {
		item := entry{rule, selected[index]}
		if moving[index] {
			moved = append(moved, item)
			continue
		}
		if index < to {
			insert++
		}
		rest = append(rest, item)
	}
	order := slices.Insert(rest, insert, moved...)
	changed := false
	for index, item := range order {
		changed = changed || item.rule != rules[index]
		rules[index] = item.rule
		if selected != nil {
			if item.selected {
				selected[index] = true
			} else {
				delete(selected, index)
			}
		}
	}
	if !changed {
		return
	}
	state.recompileHighlights()
	state.save()
}

// importHighlightRules reads a JSON or legacy text file the user picked and
// appends the rules that parse to the user's rules. Rules beyond the room left
// under the cap are skipped, and a notice reports the result; the file itself
// is never kept.
func (state *State) importHighlightRules() {
	m := state.messages.Tools
	title := m.HighlightImportPickerTitle
	state.pickFileContentLimited(app.OpenFileOptions{
		Title: title,
		Filters: []app.FileFilter{
			{Name: state.noteText("Highlight rules (JSON)", "高亮规则 (JSON)", "Правила подсветки (JSON)"), Pattern: "*.json"},
			{Name: state.noteText("Highlight rules (text)", "高亮规则 (文本)", "Правила подсветки (текст)"), Pattern: "*.txt"},
		},
	}, maxHighlightImportBytes, func(name string, data []byte, tooLarge bool, err error) {
		switch {
		case errors.Is(err, app.ErrCanceled):
			return
		case isPickedFileReadError(err):
			state.showFileReadFailure(title, err, state.messages.ActionFeedback.ReadFailed)
			return
		case err != nil:
			state.showActionFailure(title, err, state.messages.ActionFeedback.FilePickerFailed)
			return
		case tooLarge:
			state.showActionWarning(title, m.HighlightImportTooLarge)
			return
		}
		parsed, skipped, err := parseHighlightRulesFile(data, strings.EqualFold(filepath.Ext(name), ".json"))
		if err != nil {
			state.showActionWarning(title, m.HighlightImportInvalidJSON+" "+m.HighlightImportFormat)
			return
		}
		if len(parsed) == 0 {
			if skipped == 0 {
				state.showActionWarning(title, m.HighlightImportNothing+" "+m.HighlightImportFormat)
			} else {
				state.showActionWarning(title, fmt.Sprintf(m.HighlightImportAllSkippedFmt, skipped)+" "+m.HighlightImportFormat)
			}
			return
		}
		imported, full := 0, false
		for _, candidate := range parsed {
			if slices.ContainsFunc(state.highlighting.rules, func(existing highlightRule) bool {
				return existing.Preset == "" && existing.sameMatch(candidate)
			}) {
				skipped++
				continue
			}
			if state.customHighlightCount() >= maxCustomHighlightRules {
				skipped++
				full = true
				continue
			}
			state.addCustomHighlight(candidate)
			imported++
		}
		if imported == 0 {
			message := fmt.Sprintf(m.HighlightImportAllSkippedFmt, skipped)
			if full {
				message = m.HighlightErrorTooMany
			}
			state.showActionWarning(title, message)
			return
		}
		state.recompileHighlights()
		state.save()
		result := fmt.Sprintf(m.HighlightImportResultFmt, imported, skipped)
		if skipped > 0 {
			state.showActionWarning(title, result)
		} else {
			state.showActionInfo(title, result)
		}
	})
}

// maxHighlightImportBytes bounds what an import reads. Two MiB fits every
// custom rule at its maximum pattern length even when JSON escapes each byte
// as six bytes, so a valid export can always be read back.
const maxHighlightImportBytes = 2 << 20

// colorName is a color's word in the current language: a named color's, or an
// explicit color's #rrggbb form.
func (state *State) colorName(color highlight.Color) string {
	m := state.messages.Tools
	switch color {
	case highlight.Red:
		return m.ColorRed
	case highlight.Yellow:
		return m.ColorYellow
	case highlight.Green:
		return m.ColorGreen
	case highlight.Cyan:
		return m.ColorCyan
	case highlight.Blue:
		return m.ColorBlue
	case highlight.Magenta:
		return m.ColorMagenta
	}
	return color.Name()
}

// ruleColor is the color a rule paints with, as a swatch shows it: a named
// color's in the terminal's scheme, or an explicit color as the user chose it.
func (state *State) ruleColor(color highlight.Color) gfx.Color {
	if color.IsCustom() {
		red, green, blue := color.Channels()
		return gfx.RGB(red, green, blue)
	}
	ansi := state.termPal.ansi[color.ANSI()]
	return gfx.RGB(ansi[0], ansi[1], ansi[2])
}

// declareHighlightDialog declares the rule editor as a dialog of the workbench
// page.
func (state *State) declareHighlightDialog() {
	m := state.messages.Tools
	form := &state.highlighting
	title, save := m.HighlightDialogTitle, m.HighlightSave
	if form.isEditing {
		title, save = state.messages.RuleManagement.HighlightEditTitle, state.messages.Autofill.Save
	}
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 520, "", withError(148+2*dialogRowHeight(ui.PageTheme()), form.dialogError)) // the pattern, the name, two boxes and the colors
	// No scrim dismiss: a press beside the form must not discard its input.
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Width: 520, Height: height, Layer: dialogLayer,
		Scope: dialogScope, CloseID: hitHighlightClose, InitialFocusID: hitHighlightPattern,
	})
	dialog.Body(func() { state.declareHighlightDialogBody() })
	dialog.Footer(func() {
		if preset, shipped := state.highlightFormShipped(); preset {
			// The click reaches clickHighlightDialog by the button's identity.
			dialogButton(m.HighlightRestoreDefault, components.ButtonDefault, shipped).Hit(hitHighlightReset, m.HighlightRestoreDefault)
			ui.Spacer().Grow(1)
		}
		if dialogButton(state.messages.Cancel, components.ButtonSecondary, false).Clicked() {
			ui.After(func() { state.clickHighlightDialog(hitHighlightCancel) })
		}
		if dialogButton(save, components.ButtonPrimary, false).Clicked() {
			ui.After(func() { state.clickHighlightDialog(hitHighlightSubmit) })
		}
	})
}

// declareHighlightDialogBody lays out the rule dialog: the pattern and name
// fields, the two checkboxes, the colors and the error.
func (state *State) declareHighlightDialogBody() {
	form, m, pal := &state.highlighting, state.messages.Tools, state.pal
	colors := highlight.Colors()
	column := ui.Column().Fill().PadSides(2, 4, 0, 4)
	column.Children(func() {
		if !form.fieldsBound {
			form.patternText.Bind(&form.pattern)
			form.nameText.Bind(&form.name)
			form.fieldsBound = true
		}
		form.patternText.Invalid = form.dialogError != ""
		ui.FormField(&form.patternForm, m.HighlightPattern).FillWidth().Height(dialogRowHeight(ui.PageTheme())).Children(func() {
			ui.TextField(&form.patternText, m.HighlightPattern, m.HighlightPatternPlaceholder, ui.WithID(hitHighlightPattern))
		})
		// An unnamed rule is listed by its pattern, a preset by its shipped name,
		// which the empty field shows.
		namePlaceholder := m.HighlightNamePlaceholder
		if name := state.presetName(form.editRule.Preset); form.isEditing && name != "" {
			namePlaceholder = name
		}
		ui.FormField(&form.nameForm, m.HighlightName).FillWidth().Height(dialogRowHeight(ui.PageTheme())).MarginTop(12).Children(func() {
			ui.TextField(&form.nameText, m.HighlightName, namePlaceholder, ui.WithID(hitHighlightName))
		})
		state.declareDialogCheck(hitHighlightRegex, m.HighlightRegex, form.regex, 11, 0)
		state.declareDialogCheck(hitHighlightCase, m.HighlightCase, form.folded, 12, 0)
		ui.Text(m.HighlightColor).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.muted).LineHeight(18).MarginSides(19, 0, 4, 2)
		ui.Row().Gap(8).Items(ui.Center).MarginSides(0, 0, 0, 2).Children(func() {
			for index, color := range colors {
				selected := form.color == color
				label := state.colorName(color)
				swatch := ui.ColorSwatch(state.ruleColor(color), selected, label).Size(30, 30).Hit(hitHighlightColorList.At(index), label)
				if swatch.Clicked() {
					form.color = color
					form.colorValue = state.ruleColor(color)
				}
			}
			ui.ColorPicker(&form.colorPicker, &form.colorValue, m.HighlightCustomColor, ui.WithID(hitHighlightCustomColor)).
				RoundTrigger().TriggerIcon(&icons.Pipette).NoColor(!form.color.IsCustom()).Size(30, 30).
				PanelLabels(components.ColorPickerLabels{
					Color: m.HighlightCustomColor, Saturation: state.messages.ColorPickerSV, Hue: state.messages.ColorPickerHue,
					Hex: state.messages.FieldColorCustom, Clear: state.messages.ColorPickerClear,
					Cancel: state.messages.Cancel, Apply: state.messages.ColorPickerApply,
				})
			if form.colorPicker.Applied() {
				if form.colorValue.Alpha > 0 {
					channels := rgb8(form.colorValue)
					form.color = highlight.RGB(channels[0], channels[1], channels[2])
				} else {
					// Clear leaves the rule without a color, which it cannot be
					// saved as: the chosen color stays and the picker shows it
					// again next time.
					form.colorValue = state.ruleColor(form.color)
				}
			}
		})
		if form.dialogError != "" {
			ui.TextSelectionArea(&form.dialogErrorSelection).Children(func() {
				ui.Text(form.dialogError).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.danger).LineHeight(18).MarginSides(12, 0, 0, 0)
			})
		}
	})
}

// paintHelpIcon draws a question mark in bounds that shows hint as a tooltip when
// the pointer rests on it.
func (state *State) paintHelpIcon(canvas *gfx.Canvas, id gfx.ID, hint string, bounds gfx.Rect) {
	if hint == "" || bounds.Width <= 0 || bounds.Height <= 0 {
		return
	}
	canvas.HitWithOptions(id, bounds, hint, gfx.HitOptions{Role: gfx.RoleButton, SkipFocus: true, Hint: hint})
	paintIcon(canvas, iconHelp, insetRect(bounds, 0.08), state.pal.muted)
}

// paintHighlightSettings is the Keyword highlighting group of Settings: the
// switch for all of it and the way to its rules, where they are added, edited,
// ordered and imported.
func (state *State) paintHighlightSettings(page *settingsPage) {
	m := state.messages.Tools
	page.group(m.HighlightGroup, func() {
		page.toggleRow(m.HighlightEnabled, m.HighlightEnabledDescription, !state.highlighting.off, hitSettingsHighlightToggle)
		page.actionRow(m.HighlightRules, fmt.Sprintf(state.messages.RuleManagement.CountFmt, len(state.highlighting.rules)), false,
			components.ButtonAction{ID: hitSettingsHighlightManage, Label: state.messages.RuleManagement.Manage, Variant: components.ButtonDefault})
	})
}

// restoreHighlightRules rebuilds the list from a saved state. The saved rules
// come in their order; a preset the file does not hold is one the user left as
// it ships, or one newer than the file, and takes its shipped place among them.
// A file from before presets were listed held only the user's rules, which
// came before every preset, and a switch for all the presets at once. An entry
// that cannot be used (a pattern that no longer compiles, an unknown color or
// preset, a second entry for one preset) is dropped rather than carried along.
func (state *State) restoreHighlightRules(saved savedState) {
	state.highlighting.off = saved.HighlightOff
	entries := slices.Clone(saved.Highlights)
	slices.SortStableFunc(entries, func(left, right savedHighlight) int { return left.Order - right.Order })
	type placed struct {
		rule  highlightRule
		order int
	}
	list := make([]placed, 0, len(entries)+len(highlight.Presets()))
	present := map[string]bool{}
	custom := 0
	for _, entry := range entries {
		rule := highlightRule{
			Name: cleanHighlightName(entry.Name), Pattern: entry.Pattern, Regex: entry.Regex, CaseSensitive: entry.CaseSensitive,
			Color: highlight.ColorFromName(entry.Color), Off: entry.Off, Preset: entry.Preset,
		}
		if rule.Preset != "" {
			preset, ok := highlight.PresetByID(rule.Preset)
			if !ok || present[rule.Preset] {
				continue
			}
			// A preset is kept whatever its entry holds: what cannot be used of it
			// is what it ships with, and an empty pattern is the shipped one.
			shipped := presetHighlightRule(preset)
			if highlight.ColorFromName(entry.Color) == highlight.None {
				rule.Color = shipped.Color
			}
			if rule.Pattern == "" || highlight.Validate(rule.compiled()) != nil {
				rule.Pattern, rule.Regex, rule.CaseSensitive = shipped.Pattern, shipped.Regex, shipped.CaseSensitive
			}
			present[rule.Preset] = true
		} else {
			if custom == maxCustomHighlightRules || highlight.Validate(rule.compiled()) != nil {
				continue
			}
			custom++
		}
		list = append(list, placed{rule, entry.Order})
	}
	legacy := len(present) == 0
	for index, preset := range highlight.Presets() {
		if present[preset.ID] {
			continue
		}
		rule := presetHighlightRule(preset)
		rule.Off = legacy && saved.HighlightBuiltin == "off"
		list = append(list, placed{rule, index})
	}
	// The ones added take the order they ship in, which is where the record of
	// an untouched preset would have put them; a stable sort keeps the user's
	// rules of a file from before ahead of them.
	slices.SortStableFunc(list, func(left, right placed) int { return left.order - right.order })
	state.highlighting.rules = state.highlighting.rules[:0]
	for _, item := range list {
		state.highlighting.rules = append(state.highlighting.rules, item.rule)
	}
}

// savedHighlightRules is the list as the state file keeps it.
func (state *State) savedHighlightRules() []savedHighlight {
	saved := make([]savedHighlight, 0, len(state.highlighting.rules))
	for index, rule := range state.highlighting.rules {
		entry := savedHighlight{
			Name: rule.Name, Preset: rule.Preset, Pattern: rule.Pattern, Regex: rule.Regex, CaseSensitive: rule.CaseSensitive,
			Color: rule.Color.Name(), Off: rule.Off, Order: index,
		}
		if preset, ok := highlight.PresetByID(rule.Preset); ok && !rule.patternEdited(preset) {
			entry.Pattern, entry.Regex, entry.CaseSensitive = "", false, false
		}
		saved = append(saved, entry)
	}
	return saved
}

// maxHighlightName bounds a rule's name.
const maxHighlightName = 80

// cleanHighlightName is a saved name fit for one line of the list.
func cleanHighlightName(name string) string {
	name = strings.Join(strings.Fields(name), " ")
	if len(name) > maxHighlightName {
		cut := maxHighlightName
		for cut > 0 && !utf8.RuneStart(name[cut]) {
			cut--
		}
		name = name[:cut]
	}
	return name
}

// restoreTerminalTools loads the highlight rules and snippets of a saved state.
// An entry that cannot be used (a pattern that no longer compiles, an unknown
// color, a snippet with no name) is dropped rather than carried along.
func (state *State) restoreTerminalTools(saved savedState) {
	state.restoreHighlightRules(saved)
	clear(state.snippets.list)
	state.snippets.list = state.snippets.list[:0]
	state.snippets.customGroups = state.snippets.customGroups[:0]
	clear(state.snippets.groupColors)
	state.snippets.groups = state.snippets.groups[:0]
	state.snippets.created = make(map[string]int, len(saved.Snippets))
	for _, entry := range saved.Snippets {
		if entry.RecordID != "" {
			state.snippets.created[entry.RecordID] = len(state.snippets.created)
		}
	}
	for _, group := range saved.SnippetGroups {
		clean := restoreSnippetGroup(group.Name)
		if clean == "" {
			continue
		}
		state.snippets.groups = append(state.snippets.groups, clean)
		if color, ok := normalizeHostColor(group.Color); ok && color != "" {
			state.snippets.setGroupColor(clean, color)
		}
		// A record written before colors existed had no Explicit field, and
		// every one of those was a folder the user made.
		if group.Explicit == nil || *group.Explicit {
			state.snippets.customGroups = append(state.snippets.customGroups, clean)
		}
	}
	// The list is rebuilt from scratch, so a menu opened on one of its rows or
	// chips no longer names the snippet it showed.
	state.snippetMenu.open = false
	state.snippets.resetSnippetPreview()
	slices.SortStableFunc(saved.Snippets, func(left, right savedSnippet) int {
		switch {
		case left.Order < right.Order:
			return -1
		case left.Order > right.Order:
			return 1
		}
		return 0
	})
	for _, entry := range saved.Snippets {
		clean := snippet{
			recordID: entry.RecordID, Name: cleanSnippetText(entry.Name, maxSnippetName),
			Command: cleanSnippetMultiline(entry.Command, maxSnippetCommand),
			Note:    cleanSnippetMultiline(entry.Note, maxSnippetCommand),
			Run:     entry.Run, Background: entry.Background, Lines: entry.Lines, NoBarHint: entry.NoBarHint, BoundHost: entry.BoundHost,
			Group: restoreSnippetGroup(entry.Group), Icon: snippetIconFrom(entry.Icon),
		}
		if clean.Name == "" || clean.Command == "" {
			continue
		}
		// A chord a built-in action or an earlier snippet has is not given twice.
		if chord, ok := entry.shortcut(); ok && validForSnippet(chord) && state.chordOwner(chord, len(state.snippets.list)) == "" {
			clean.Shortcut = chord
		}
		state.snippets.list = append(state.snippets.list, clean)
	}
	// A shortcut kept by a build before it traveled with the snippet goes to the
	// first snippet of that name that has none.
	for _, entry := range saved.SnippetShortcuts {
		chord, ok := keymap.Parse(gfx.Modifiers(entry.Modifiers), entry.Key)
		if !ok {
			continue
		}
		for index := range state.snippets.list {
			// The first snippet of that name without a shortcut takes it; a chord
			// that a built-in action or an earlier snippet has is not given twice.
			if snippet := &state.snippets.list[index]; snippet.Name == entry.Name && !snippet.Shortcut.Valid() {
				if validForSnippet(chord) && state.chordOwner(chord, index) == "" {
					snippet.Shortcut = chord
				}
				break
			}
		}
	}
	state.commands.pins.ids = slices.Clone(saved.ComposerPins)
	state.refreshSnippets()
	state.commands.composer.open = saved.ComposerShown
	state.commands.shown = saved.CommandsShown
	state.commands.sidebarLeft = saved.CommandsSidebarLeft
	state.commands.placement = commandsPlacementBottom
	if saved.CommandsSide {
		state.commands.placement = commandsPlacementSide
	}
	state.commands.sort = commandsSortFromString(saved.CommandsSort)
	state.commands.width = saved.CommandsWidth
	state.commands.rows = saved.CommandsRows
	state.commands.hostGroups = make(map[string]string)
	for id, group := range saved.CommandsHostGroups {
		if id != "" && validSnippetGroup(group) {
			state.commands.hostGroups[id] = normalizeSnippetGroupPath(group)
		}
	}
	state.reconcileCommandHostGroups()
	state.commands.hiddenGroups = make(map[string]bool)
	for _, group := range saved.CommandsHiddenGroups {
		if group == "" {
			state.commands.hiddenGroups[""] = true
			continue
		}
		if key := strings.ToLower(restoreSnippetGroup(group)); key != "" {
			state.commands.hiddenGroups[key] = true
		}
	}
	state.commands.collapsedGroups = make(map[string]bool)
	for _, group := range saved.CommandsCollapsedGroups {
		if key := strings.ToLower(restoreSnippetGroup(group)); key != "" {
			state.commands.collapsedGroups[key] = true
		}
	}
	state.recompileHighlights()
}
