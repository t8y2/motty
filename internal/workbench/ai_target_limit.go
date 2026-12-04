package workbench

import (
	"strconv"

	"github.com/vivaui/viva/ui"
)

var (
	hitAISetTargetLimitMinus = tree.ID(aiSettingsHits, "ai-set-target-limit-minus")
	hitAISetTargetLimitValue = tree.ID(aiSettingsHits, "ai-set-target-limit-value")
	hitAISetTargetLimitPlus  = tree.ID(aiSettingsHits, "ai-set-target-limit-plus")
)

func (state *State) aiSetTargetLimit(limit int) {
	limit = min(max(limit, aiTargetsMin), aiTargetsMax)
	if limit != state.aiTargetLimit() {
		state.aiPut("ai.max_targets", strconv.Itoa(limit))
	}
}

func (state *State) aiBeginTargetLimitEdit() {
	state.ai.cfg.targetLimitEdit.begin(state.aiTargetLimit(), 2)
}

func (state *State) aiCommitTargetLimit() {
	if value, ok := state.ai.cfg.targetLimitEdit.commit(); ok {
		state.aiSetTargetLimit(value)
	}
}

func (state *State) aiTargetLimitBy(delta int) {
	state.aiCommitTargetLimit()
	state.aiSetTargetLimit(state.aiTargetLimit() + delta)
}

func (state *State) paintAITargetLimit(page *settingsPage) {
	limit, m := state.aiTargetLimit(), state.messages.AISettings
	page.lineWith(m.TargetLimit, m.TargetLimitDesc, aiStepsControlWidth, func() {
		ui.Row(page.c).Gap(6).Shrink(0).Items(ui.Center).Children(func() {
			page.button(hitAISetTargetLimitMinus, "−", aiButtonOutline, limit <= aiTargetsMin)
			state.ai.cfg.targetLimitEdit.declare(page.c, hitAISetTargetLimitValue, m.TargetLimit, aiStepsValueWidth, limit, 2)
			page.button(hitAISetTargetLimitPlus, "+", aiButtonOutline, limit >= aiTargetsMax)
		})
	})
}
