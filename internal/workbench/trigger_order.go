package workbench

import (
	"fmt"
	"slices"

	"motty/internal/trigger"
)

// Rule order controls both action order and Stop Processing Triggers.
func (state *State) moveTriggerRules(rows []int, to int) {
	rules := state.triggers.rules
	if len(rows) == 0 || to < 0 || to > len(rules) {
		return
	}
	moving := make(map[int]bool)
	for _, index := range rows {
		if index < 0 || index >= len(rules) {
			return
		}
		moving[index] = true
	}
	type entry struct {
		rule     *trigger.Rule
		selected bool
	}
	var moved, rest []entry
	insert := 0
	for index, rule := range rules {
		item := entry{rule: rule, selected: state.ruleManager.selected[index]}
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
	updated := make([]*trigger.Rule, len(order))
	for index, item := range order {
		updated[index] = item.rule
	}
	if slices.Equal(updated, rules) {
		return
	}
	if err := state.commitTriggerRules(updated, nil); err != nil {
		state.status = fmt.Sprintf(state.messages.StatusSaveFailedFmt, err)
		return
	}
	clear(state.ruleManager.selected)
	for index, item := range order {
		if item.selected {
			state.ruleManager.selected[index] = true
		}
	}
}
