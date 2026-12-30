package workbench

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/autofill"
	"motty/internal/trigger"
)

var ruleManagerHits = tree.Feature("rule-manager")

var (
	hitSettingsHighlightManage = tree.ID(ruleManagerHits, "highlight-manage")
	hitSettingsAutofillManage  = tree.ID(ruleManagerHits, "autofill-manage")
	hitRuleManagerClose        = tree.ID(ruleManagerHits, "close")
	hitRuleManagerAll          = tree.ID(ruleManagerHits, "all")
	hitRuleManagerAdd          = tree.ID(ruleManagerHits, "add")
	hitRuleManagerImport       = tree.ID(ruleManagerHits, "import")
	hitRuleManagerExport       = tree.ID(ruleManagerHits, "export")
	hitRuleManagerDelete       = tree.ID(ruleManagerHits, "delete")
	hitRuleManagerSelect       = tree.Sub(ruleManagerHits, tree.Name("select"))
	hitRuleManagerEdit         = tree.Sub(ruleManagerHits, tree.Name("edit"))
	hitRuleManagerToggle       = tree.Sub(ruleManagerHits, tree.Name("toggle")) // + index of a highlight rule
	hitRuleManagerHandles      = tree.Sub(ruleManagerHits, tree.Name("handle")) // + index of a highlight rule
)

type ruleManagerUI struct {
	kind      ruleDeleteKind
	selected  map[int]bool
	returning bool
	rows      ui.ListState
	list      *ui.ScrollState
	bounds    gfx.Rect
}

func (state *State) openRuleManager(kind ruleDeleteKind) {
	state.ruleManager = ruleManagerUI{kind: kind, selected: make(map[int]bool)}
	state.modal = modalRuleManager
}

func (state *State) ruleManagerCount() int {
	if state.ruleManager.kind == ruleDeleteTrigger {
		return len(state.triggers.rules)
	}
	if state.ruleManager.kind == ruleDeleteAutofill {
		return len(state.autofillRules.rules)
	}
	return len(state.highlighting.rules)
}

// ruleSelectable reports whether row index can be chosen for deleting: every
// autofill rule and the user's highlight rules, but not a preset, which is
// turned off instead.
func (state *State) ruleSelectable(index int) bool {
	if index < 0 || index >= state.ruleManagerCount() {
		return false
	}
	if state.ruleManager.kind == ruleDeleteTrigger {
		return true
	}
	if state.ruleManager.kind == ruleDeleteAutofill {
		return true
	}
	return index >= 0 && index < len(state.highlighting.rules) && state.highlighting.rules[index].Preset == ""
}

// ruleSelectableCount is how many rows Select all chooses.
func (state *State) ruleSelectableCount() int {
	if state.ruleManager.kind == ruleDeleteTrigger {
		return len(state.triggers.rules)
	}
	if state.ruleManager.kind == ruleDeleteAutofill {
		return len(state.autofillRules.rules)
	}
	return state.customHighlightCount()
}

func (state *State) clickRuleManager(id gfx.ID) {
	manager := &state.ruleManager
	count := state.ruleManagerCount()
	switch {
	case id == hitRuleManagerClose:
		state.closeModal()
	case id == hitRuleManagerAll:
		if len(manager.selected) == state.ruleSelectableCount() {
			clear(manager.selected)
		} else {
			for index := range count {
				if state.ruleSelectable(index) {
					manager.selected[index] = true
				}
			}
		}
	case id.Scope() == hitRuleManagerSelect:
		if index, ok := id.In(hitRuleManagerSelect); ok && state.ruleSelectable(index) {
			if manager.selected[index] {
				delete(manager.selected, index)
			} else {
				manager.selected[index] = true
			}
		}
	case id.Scope() == hitRuleManagerEdit:
		if index, ok := id.In(hitRuleManagerEdit); ok && index >= 0 && index < count {
			manager.returning = true
			if manager.kind == ruleDeleteAutofill {
				state.openAutofillDialog(state.autofillRules.rules[index])
			} else if manager.kind == ruleDeleteTrigger {
				state.openTriggerDialog(state.triggers.rules[index])
			} else {
				state.openHighlightEdit(index)
			}
		}
	case id.Scope() == hitAutofillToggleList && manager.kind == ruleDeleteAutofill:
		if index, ok := id.In(hitAutofillToggleList); ok {
			state.toggleAutofillRule(index)
		}
	case id.Scope() == hitRuleManagerToggle && manager.kind == ruleDeleteHighlight:
		if index, ok := id.In(hitRuleManagerToggle); ok {
			state.toggleHighlightRule(index)
		}
	case id.Scope() == hitRuleManagerToggle && manager.kind == ruleDeleteTrigger:
		if index, ok := id.In(hitRuleManagerToggle); ok {
			state.toggleTriggerRule(index)
		}
	case id == hitRuleManagerAdd:
		if manager.kind == ruleDeleteTrigger && count < trigger.MaxRules {
			manager.returning = true
			state.openTriggerDialog(nil)
		} else if manager.kind == ruleDeleteAutofill && count < autofill.MaxRules {
			manager.returning = true
			state.openAutofillDialog(nil)
		} else if manager.kind == ruleDeleteHighlight && state.customHighlightCount() < maxCustomHighlightRules {
			manager.returning = true
			state.openHighlightDialog()
		}
	case id == hitRuleManagerImport && manager.kind == ruleDeleteHighlight:
		state.importHighlightRules()
	case id == hitRuleManagerImport && manager.kind == ruleDeleteTrigger:
		state.importTriggers()
	case id == hitRuleManagerExport && manager.kind == ruleDeleteHighlight:
		state.exportHighlightRules()
	case id == hitRuleManagerExport && manager.kind == ruleDeleteTrigger:
		state.exportTriggers()
	case id == hitRuleManagerDelete:
		state.askDeleteSelectedRules()
	}
}

func (state *State) declareRuleManager() {
	manager, m := &state.ruleManager, state.messages.RuleManagement
	count := state.ruleManagerCount()
	highlights := manager.kind == ruleDeleteHighlight
	reorderable := highlights || manager.kind == ruleDeleteTrigger
	title, add, full := state.messages.Tools.HighlightGroup, state.messages.Tools.HighlightAdd, state.customHighlightCount() >= maxCustomHighlightRules
	if !highlights {
		title, add, full = state.messages.Autofill.Group, state.messages.Autofill.Add, count >= autofill.MaxRules
	}
	if manager.kind == ruleDeleteTrigger {
		title, add, full = state.messages.Triggers.Group, state.messages.Triggers.Add, count >= trigger.MaxRules
	}
	rows := &manager.rows
	rows.NoTypeahead = true
	rows.Label = func(index int) string { return state.ruleManagerRowName(index) }
	rows.Reorder, rows.Handle = nil, 0
	if highlights {
		// The order is which rule colors text two of them match; the handle
		// moves a row, so its body keeps the clicks of its controls.
		rows.Reorder = state.moveHighlightRules
		rows.Handle = hitRuleManagerHandles
	}
	if manager.kind == ruleDeleteTrigger {
		rows.Reorder = state.moveTriggerRules
		rows.Handle = hitRuleManagerHandles
	}
	viewport := dialogViewport()
	height := min(float32(640), dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 760, "", 44+float32(max(1, min(count, 7)))*68))
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Width: 760, Height: height, Layer: dialogLayer,
		Scope: dialogScope, CloseID: hitRuleManagerClose, InitialFocusID: hitRuleManagerClose,
	})
	dialog.Body(func() {
		ui.Column().Fill().Gap(12).Children(func() {
			ui.Row().FillWidth().Height(32).Items(ui.Center).Gap(12).Children(func() {
				selectable := state.ruleSelectableCount()
				all := selectable > 0 && len(manager.selected) == selectable
				label := m.SelectAll
				if all {
					label = m.ClearSelection
				}
				side := components.CheckboxExtent(*ui.PageTheme())
				checkbox := ui.Slot().Size(22, 24).Shrink(0)
				if reorderable {
					checkbox.MarginLeft(42) // over the rows' checkboxes, past their handles
				}
				checkbox.Children(func() {
					// The page control binds a copy: the dialog's dispatcher owns the
					// real selection, as the component did.
					box := ui.Checkbox(&all, "").Absolute().Left(0).Top(0).Size(side, side).Hit(hitRuleManagerAll, label)
					if selectable == 0 {
						box.Disabled(true)
					}
				})
				countText := ui.Text(fmt.Sprintf(m.CountFmt, count)).FontSize(metrics.FontSizeM).Color(state.pal.text)
				if selectable > 0 {
					countText.LabelFor(hitRuleManagerAll).Label(label)
				}
				ui.Spacer().Grow(1)
				ui.Text(fmt.Sprintf(m.SelectedFmt, len(manager.selected))).FontSize(metrics.FontSizeS).Color(state.pal.muted)
			})
			if count == 0 {
				ui.Text(m.Empty).FontSize(metrics.FontSizeM).Color(state.pal.muted).Margin(16)
				return
			}
			// The list draws its own drag over its rows, so where it lies (for the
			// wheel) is read from the area around it.
			area := ui.Column().FillWidth().Grow(1).Basis(0)
			area.Children(func() {
				list := ui.List(rows, count, state.declareRuleManagerRow).Fill().PadSides(0, 14, 0, 0).
					AlwaysScrollbars().ScrollbarSize(10).Label(title)
				manager.list = list.ScrollState()
			})
			area.DrawOver(func(d *ui.DrawContext) { manager.bounds = d.Rect })
		})
	})
	dialog.Footer(func() {
		actions := []components.ButtonAction{
			{ID: hitRuleManagerDelete, Label: m.DeleteSelected, Variant: components.ButtonDanger, Outline: true, Disabled: len(manager.selected) == 0},
		}
		if highlights {
			actions = append(actions, components.ButtonAction{ID: hitRuleManagerImport, Label: state.messages.Tools.HighlightImport, Variant: components.ButtonDefault, Disabled: full})
			actions = append(actions, components.ButtonAction{ID: hitRuleManagerExport, Label: state.messages.Tools.HighlightExport, Variant: components.ButtonDefault, Disabled: state.customHighlightCount() == 0})
		}
		if manager.kind == ruleDeleteTrigger {
			actions = append(actions,
				components.ButtonAction{ID: hitRuleManagerImport, Label: state.messages.Triggers.Import, Variant: components.ButtonDefault, Disabled: full},
				components.ButtonAction{ID: hitRuleManagerExport, Label: state.messages.Triggers.Export, Variant: components.ButtonDefault, Disabled: len(manager.selected) == 0})
		}
		actions = append(actions,
			components.ButtonAction{ID: hitRuleManagerAdd, Label: add, Variant: components.ButtonDefault, Disabled: full},
			components.ButtonAction{ID: hitRuleManagerClose, Label: m.Close, Variant: components.ButtonSecondary})
		state.dialogActionFooter(actions...)
	})
}

// ruleManagerRowName is the name of row index in the list.
func (state *State) ruleManagerRowName(index int) string {
	if state.ruleManager.kind == ruleDeleteTrigger {
		if index >= 0 && index < len(state.triggers.rules) {
			return state.triggers.rules[index].Name
		}
		return ""
	}
	if state.ruleManager.kind == ruleDeleteAutofill {
		if index < len(state.autofillRules.rules) {
			return state.autofillRules.rules[index].Name
		}
		return ""
	}
	if index < len(state.highlighting.rules) {
		return state.highlightRuleName(state.highlighting.rules[index])
	}
	return ""
}

// highlightRuleDetail is the line under a highlight rule's name: its color and
// kind, and its pattern when the name is not the pattern.
func (state *State) highlightRuleDetail(rule highlightRule) string {
	tools := state.messages.Tools
	detail := tools.HighlightKindText
	switch {
	case rule.Regex && rule.CaseSensitive:
		detail = tools.HighlightKindRegexCase
	case rule.Regex:
		detail = tools.HighlightKindRegex
	case rule.CaseSensitive:
		detail = tools.HighlightKindTextCase
	}
	detail = state.colorName(rule.Color) + " " + detail
	if state.highlightRuleName(rule) != rule.Pattern {
		detail += "  " + rule.Pattern
	}
	return detail
}

func (state *State) declareRuleManagerRow(row ui.ListRow) {
	index := row.Index
	manager, m := &state.ruleManager, state.messages.Autofill
	name, detail := state.ruleManagerRowName(index), ""
	var scope, pattern string
	on := true
	if manager.kind == ruleDeleteAutofill {
		rule := state.autofillRules.rules[index]
		scope = m.ScopeAll
		if len(rule.Scope) > 0 {
			scope = fmt.Sprintf(m.ScopeFmt, strings.Join(rule.Scope, ", "))
		}
		detail = state.sendKindName(rule.Send)
		if rule.Enter {
			detail += " + " + m.WithEnter
		}
		if rule.WaitForTOTP {
			detail += " · " + m.WaitForTOTP
		}
		if rule.SkipConfirm {
			detail += " · " + m.SkipConfirm
		}
		pattern = rule.Pattern
		on = rule.Enabled
	} else if manager.kind == ruleDeleteTrigger {
		rule := state.triggers.rules[index]
		scope = m.ScopeAll
		if len(rule.Scope) > 0 {
			scope = fmt.Sprintf(m.ScopeFmt, strings.Join(rule.Scope, ", "))
		}
		detail = state.triggerActionName(rule.Kind())
		pattern = rule.Pattern
		on = rule.Enabled
	} else {
		rule := state.highlighting.rules[index]
		detail = state.highlightRuleDetail(rule)
		on = !rule.Off
	}
	element := row.Element.Height(68).Items(ui.Center).Gap(14).PadSides(0, 14, 0, 8)
	if manager.selected[index] {
		element = element.Background(state.pal.accentSoft)
	}
	element.Children(func() {
		if manager.kind == ruleDeleteHighlight || manager.kind == ruleDeleteTrigger {
			reorderHandle(hitRuleManagerHandles.At(index), fmt.Sprintf(state.messages.Tools.HighlightHandleFmt, name), false, 40)
		}
		selectBox := ui.Slot().Size(22, 24).Shrink(0)
		if state.ruleSelectable(index) {
			selectBox.Children(func() {
				selected := manager.selected[index]
				side := components.CheckboxExtent(*ui.PageTheme())
				ui.Checkbox(&selected, "").Absolute().Left(0).Top(0).Size(side, side).Hit(hitRuleManagerSelect.At(index), name)
			})
		}
		if manager.kind == ruleDeleteHighlight {
			ui.Slot().Size(10, 24).Shrink(0).Background(state.ruleColor(state.highlighting.rules[index].Color)).Radius(cornerPx(2))
		}
		textColor := state.pal.text
		if !on {
			textColor = state.pal.muted
		}
		info := ui.Column().Grow(1).Basis(0).Gap(4)
		if state.ruleSelectable(index) {
			info.LabelFor(hitRuleManagerSelect.At(index))
		}
		info.Children(func() {
			ui.Text(name).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(textColor).MaxLines(1)
			ui.Row().FillWidth().Gap(10).Items(ui.Center).Children(func() {
				for _, value := range []string{detail, scope, pattern} {
					if value != "" {
						ui.Text(value).FontSize(metrics.FontSizeS).Color(state.pal.muted).Ellipsis().EllipsisTooltip(true)
					}
				}
			})
		})
		toggle := ui.Slot().Size(52, 32).Shrink(0)
		toggle.Children(func() {
			id, label := hitAutofillToggleList.At(index), m.TurnOn
			if on {
				label = m.TurnOff
			}
			label += ": " + name
			if manager.kind == ruleDeleteTrigger {
				id = hitRuleManagerToggle.At(index)
			}
			if manager.kind == ruleDeleteHighlight {
				id, label = hitRuleManagerToggle.At(index), fmt.Sprintf(state.messages.Tools.HighlightTurnOnFmt, name)
				if on {
					label = fmt.Sprintf(state.messages.Tools.HighlightTurnOffFmt, name)
				}
			}
			width, height := components.SwitchExtent(*ui.PageTheme(), false)
			state.switchBox(id, state.pageFlag(on), label).Absolute().Left(10).Top(7).Size(width, height)
		})
		state.declareIconButton(hitRuleManagerEdit.At(index), iconPencil, m.Edit+": "+name, false, iconButtonQuiet).Size(32, 32)
	})
}

// scrollRuleManager gives the wheel over the list to the page's scroll area, and keeps it
// from reaching what lies behind the dialog.
func (state *State) scrollRuleManager(event gfx.ScrollEvent) gfx.EventResult {
	result := gfx.EventResult{Handled: true}
	if pointInRect(event.X, event.Y, state.ruleManager.bounds) {
		result = state.windowPage().RouteWheel(event)
		result.Handled = true
	}
	return result
}
