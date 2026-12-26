package workbench

import (
	"slices"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/commandsafety"
	"motty/internal/i18n"
)

var (
	safetyRuleToggle   = tree.Sub(settingsHits, tree.Name("command-safety-toggle"))
	safetyRuleEdit     = tree.Sub(settingsHits, tree.Name("command-safety-edit"))
	safetyRuleRestore  = tree.Sub(settingsHits, tree.Name("command-safety-restore"))
	safetyRuleDelete   = tree.Sub(settingsHits, tree.Name("command-safety-delete"))
	safetyRuleAdd      = tree.ID(settingsHits, "command-safety-add")
	safetyRuleExpand   = tree.ID(settingsHits, "command-safety-expand")
	safetyMasterToggle = tree.ID(settingsHits, "command-safety-enabled")
	safetyRuleSave     = tree.ID(settingsHits, "command-safety-save")
	safetyRuleCancel   = tree.ID(settingsHits, "command-safety-cancel")
	safetyRuleField    = tree.Sub(settingsHits, tree.Name("command-safety-field"))
)

type commandSafetyRuleEdit struct {
	open   bool
	row    int
	rule   commandsafety.Rule
	err    string
	fields [3]ui.Field
}

func (edit *commandSafetyRuleEdit) load(rule commandsafety.Rule, row int) {
	*edit = commandSafetyRuleEdit{open: true, row: row, rule: rule}
	for i, value := range []string{rule.Name, rule.Pattern, rule.Detail} {
		edit.fields[i].SetText(value)
	}
}

func (state *State) setCommandSafetyRules(records []commandsafety.Rule) {
	state.commandSafetyRules = slices.Clone(records)
	state.commandSafetyMatcher = commandsafety.CompileRules(records)
}

func (state *State) safetySetting(en, zh, tw string) string {
	switch state.language {
	case i18n.Chinese:
		return zh
	case i18n.TraditionalChinese:
		return tw
	default:
		return en
	}
}

func (state *State) safetyRuleRows() []commandsafety.Rule {
	var rows []commandsafety.Rule
	for _, id := range commandsafety.BuiltinIDs() {
		rule := commandsafety.Rule{Builtin: id}
		for _, saved := range state.commandSafetyRules {
			if saved.Builtin == id {
				rule = saved
			}
		}
		rows = append(rows, rule)
	}
	for _, rule := range state.commandSafetyRules {
		if rule.Builtin == "" {
			rows = append(rows, rule)
		}
	}
	return rows
}

func (state *State) storeSafetyRuleRows(rows []commandsafety.Rule) {
	state.setCommandSafetyRules(rows)
	state.save()
}

func (state *State) clickCommandSafetySettings(id gfx.ID) bool {
	rows, edit := state.safetyRuleRows(), &state.commandSafetyEdit
	switch id {
	case safetyRuleExpand:
		state.commandSafetyExpanded = !state.commandSafetyExpanded
		return true
	case safetyMasterToggle:
		state.commandSafetyEnabled = !state.commandSafetyEnabled
		state.save()
		return true
	case safetyRuleAdd:
		edit.load(commandsafety.Rule{}, -1)
		return true
	case safetyRuleCancel:
		*edit = commandSafetyRuleEdit{}
		return true
	case safetyRuleSave:
		if !edit.open {
			return true
		}
		rule := edit.rule
		rule.Name = strings.TrimSpace(edit.fields[0].Text())
		rule.Pattern = edit.fields[1].Text()
		rule.Detail = edit.fields[2].Text()
		if err := rule.Validate(); err != nil {
			edit.err = err.Error()
			return true
		}
		if edit.row == -1 {
			rows = append(rows, rule)
		} else if edit.row < len(rows) && rows[edit.row].Builtin == rule.Builtin {
			rows[edit.row] = rule
		} else {
			*edit = commandSafetyRuleEdit{}
			return true
		}
		state.storeSafetyRuleRows(rows)
		*edit = commandSafetyRuleEdit{}
		return true
	}
	for row, rule := range rows {
		index := row + 1
		switch id {
		case safetyRuleToggle.At(index):
			rows[row].Disabled = !rule.Disabled
			if edit.open && edit.row == row {
				edit.rule.Disabled = rows[row].Disabled
			}
			state.storeSafetyRuleRows(rows)
			return true
		case safetyRuleEdit.At(index):
			edit.load(rule, row)
			return true
		case safetyRuleRestore.At(index):
			if rule.Builtin != "" {
				rows[row] = commandsafety.Rule{Builtin: rule.Builtin, Disabled: rule.Disabled}
				*edit = commandSafetyRuleEdit{}
				state.storeSafetyRuleRows(rows)
			}
			return true
		case safetyRuleDelete.At(index):
			if rule.Builtin == "" {
				*edit = commandSafetyRuleEdit{}
				state.storeSafetyRuleRows(slices.Delete(rows, row, row+1))
			}
			return true
		}
	}
	return false
}

func (state *State) paintCommandSafetySettings(page *settingsPage) {
	l := state.safetySetting
	button := func(id gfx.ID, title string) components.ButtonAction {
		return components.ButtonAction{ID: id, Label: title, Variant: components.ButtonDefault}
	}
	page.group(l("Dangerous command confirmation", "危险命令确认", "危險命令確認"), func() {
		page.toggleRow(state.safetyMasterLabel(), "", state.commandSafetyEnabled, safetyMasterToggle)
		label := l("Expand", "展开", "展開")
		if state.commandSafetyExpanded {
			label = l("Collapse", "折叠", "收合")
		}
		page.actionRow(l("Command rules", "命令规则", "命令規則"), "", false, button(safetyRuleExpand, label))
		if !state.commandSafetyExpanded {
			return
		}
		page.actionRow(l("Custom rules", "自定义规则", "自訂規則"), l("Rules are checked before submitting commands in supported SSH shells. Regular expressions use Go syntax.", "在支持的 SSH Shell 中提交命令前检查。正则表达式使用 Go 语法。", "在支援的 SSH Shell 中提交命令前檢查。正規表示式使用 Go 語法。"), false, button(safetyRuleAdd, l("Add rule", "新建规则", "新增規則")))
		edit := &state.commandSafetyEdit
		if edit.open {
			labels := []string{
				l("Rule name", "规则名称", "規則名稱"),
				l("Regular expression", "正则表达式", "正規表示式"),
				l("Warning text", "确认提示", "確認提示"),
			}
			for i, label := range labels {
				id := safetyRuleField.At(i + 1)
				page.lineFor(id, label, "", 240, func() { ui.TextField(&edit.fields[i], label, "", ui.WithID(id)).FillWidth().Height(32) })
			}
			page.actionRowFlow(l("Edit rule", "编辑规则", "編輯規則"), edit.err, false, button(safetyRuleCancel, l("Cancel", "取消", "取消")), button(safetyRuleSave, l("Save", "保存", "儲存")))
		}
		for row, rule := range state.safetyRuleRows() {
			index, name, description := row+1, rule.Name, rule.Pattern
			if name == "" {
				name = rule.Builtin
			}
			if description == "" {
				description = l("Built-in matching", "内置匹配逻辑", "內建比對邏輯")
			}
			actions := []components.ButtonAction{button(safetyRuleEdit.At(index), l("Edit", "编辑", "編輯"))}
			if rule.Builtin == "" {
				actions = append(actions, button(safetyRuleDelete.At(index), l("Delete", "删除", "刪除")))
			} else if rule.Pattern != "" || rule.Name != "" || rule.Detail != "" {
				actions = append(actions, button(safetyRuleRestore.At(index), l("Restore built-in", "恢复内置", "還原內建")))
			}
			slot := page.lineSlot(gfx.ID{}, name, description, page.actionWidth()+aiSwitchWidth, true, nil)
			slot.Children(func() {
				gap := page.state.Theme().Metrics.GapItem
				ui.Flow().Gap(gap).LineGap(gap).FillWidth().Items(ui.Center).Justify(ui.End).Children(func() {
					page.smallButtons(false, actions)
					page.switchSlot(safetyRuleToggle.At(index), !rule.Disabled, false, name)
				})
			})
		}
	})
}

func (state *State) safetyMasterLabel() string {
	return state.safetySetting("Check dangerous commands", "校验危险命令", "檢查危險命令")
}
