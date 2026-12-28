package workbench

import (
	"fmt"
	"time"

	"motty/internal/ai/llm"
)

type aiRunPhase uint8

const (
	aiRunWaitingModel aiRunPhase = iota
	aiRunAnalyzing
	aiRunAnswering
	aiRunUsingTool
	aiRunStopping
	aiRunCompleted
	aiRunStopped
	aiRunFailed
	aiRunNeedsApproval
)

type aiRunStats struct {
	startedAt       time.Duration
	duration        time.Duration
	phase           aiRunPhase
	tool            string
	usage           llm.Usage
	usageIncomplete bool
}

func (ai *aiConversation) runStats() *aiRunStats {
	if ai.run != nil {
		return &ai.run.stats
	}
	if ai.pendingRun != nil {
		return &ai.pendingRun.stats
	}
	return ai.lastRun
}

func (state *State) aiRunStatusText() (status, usage string) {
	ai, messages := state.ai.aiConversation, state.messages.AIPanel
	stats := ai.runStats()
	active := ai.busy()
	if stats == nil {
		return "", ""
	}
	label, duration := state.aiRunLabel(ai, stats)
	durationFormat := messages.RunTotalTimeFmt
	if active {
		durationFormat = messages.RunElapsedFmt
	}
	status = label + " · " + fmt.Sprintf(durationFormat, aiRunDurationText(duration))
	if active {
		return status, ""
	}
	usage = messages.RunUsageUnknown
	if stats.usage != (llm.Usage{}) {
		usage = fmt.Sprintf(messages.RunUsageFmt, groupDigits(stats.usage.InputTokens+stats.usage.OutputTokens), groupDigits(stats.usage.InputTokens), groupDigits(stats.usage.OutputTokens))
		if stats.usage.CacheReadTokens > 0 {
			usage += fmt.Sprintf(messages.UsageCachedFmt, groupDigits(stats.usage.CacheReadTokens))
		}
		if stats.usageIncomplete {
			usage += messages.RunUsageIncomplete
		}
	}
	total := ai.totalUsage
	if total.InputTokens > stats.usage.InputTokens || total.OutputTokens > stats.usage.OutputTokens {
		usage += "\n" + fmt.Sprintf(messages.RunUsageConversationFmt, groupDigits(total.InputTokens+total.OutputTokens))
	}
	return status, usage
}

func (state *State) aiRunLabel(ai *aiConversation, stats *aiRunStats) (string, time.Duration) {
	messages := state.messages.AIPanel
	active := ai.busy()
	duration := stats.duration
	phase := stats.phase
	if active {
		duration = max(state.now()-stats.startedAt, 0)
		if phase != aiRunStopping && len(ai.approvals) > 0 {
			phase = aiRunNeedsApproval
		}
	} else if phase == aiRunNeedsApproval {
		phase = aiRunCompleted
		for _, approval := range ai.approvals {
			if approval.escalation {
				phase = aiRunNeedsApproval
				break
			}
		}
	}
	label := messages.RunWaiting
	switch phase {
	case aiRunWaitingModel:
		if duration >= 15*time.Second {
			label = messages.RunWaitingLong
		}
	case aiRunAnalyzing:
		label = messages.ThinkingNow
	case aiRunAnswering:
		label = messages.RunAnswering
	case aiRunUsingTool:
		label = fmt.Sprintf(messages.RunToolFmt, aiToolTitle(messages, stats.tool))
	case aiRunStopping:
		label = messages.RunStopping
	case aiRunCompleted:
		label = messages.RunCompleted
	case aiRunStopped:
		label = messages.RunStopped
	case aiRunFailed:
		label = messages.StatusFailed
	case aiRunNeedsApproval:
		label = messages.RunApproval
	}
	if ai.run != nil && phase != aiRunStopping && state.aiAwaitingPasswordInput(ai.run) {
		label = messages.RunAwaitingPassword
	}
	if q := ai.routing.pending; q != nil && q.kind == "fail" && q.run == ai.run && phase != aiRunStopping {
		label = messages.StatusFailed
	}
	return label, duration
}

func (state *State) aiRunActive() bool {
	return state.ai.busy()
}

// aiAwaitingPasswordInput reports whether a command is sitting at an account
// password prompt the user has to answer. The terminal that runs the command
// carries the flag; the panel tells the user why the run is paused and where to
// type.
func (state *State) aiAwaitingPasswordInput(run *aiRun) bool {
	for index := range state.sessions {
		t := state.sessions[index].term
		if t != nil && t.exec != nil && t.exec.run == run && t.exec.awaitingInput.Load() {
			return true
		}
	}
	return false
}

func (state *State) aiRecordFinishedRun(stats *aiRunStats) {
	ai := &state.ai
	ai.lastUsage = stats.usage
	ai.totalUsage = ai.totalUsage.Add(stats.usage)
	ai.lastRun = stats
}

func (state *State) aiFinishPendingRun(phase aiRunPhase) {
	pending := state.ai.pendingRun
	if pending == nil {
		return
	}
	state.ai.pendingRun = nil
	stats := &pending.stats
	stats.duration = max(state.now()-stats.startedAt, 0)
	stats.phase = phase
	state.aiRecordFinishedRun(stats)
}

func aiRunDurationText(duration time.Duration) string {
	if duration < time.Minute {
		return fmt.Sprintf("%.1fs", max(duration, 0).Seconds())
	}
	seconds := int(duration / time.Second)
	return fmt.Sprintf("%dm%02ds", seconds/60, seconds%60)
}
