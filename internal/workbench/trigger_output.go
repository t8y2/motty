package workbench

import (
	"fmt"
	"slices"

	"github.com/vivaui/viva/gfx"
	"motty/internal/trigger"
)

// writeTriggerOutput observes only decoded remote bytes that actually reach
// the screen, after transfer and integration suppression have consumed theirs.
// The observer collects matches during parsing. Sending happens after parsing,
// outside the emulator callback, so a response cannot reenter the parser.
func (state *State) writeTriggerOutput(session *Session, data []byte, hidden bool) {
	t := session.term
	if hidden || (!state.triggers.armed && t.expect == nil) || t.ended || t.shell == nil {
		t.triggers.ClearPending()
		t.writeRemote(data, state.now())
		return
	}
	now := state.now()
	generation := t.screen.BufferGeneration()
	checkGeneration := func() {
		if current := t.screen.BufferGeneration(); current != generation {
			t.triggers.ClearPending()
			generation = current
		}
	}
	usable := func(rule *trigger.Rule) bool {
		// Skip competing writes before Observe can queue a delayed action or
		// consume a once-per-session rule. Notifications can still run.
		if t.expectGuard && (rule.Kind() == trigger.SendText || rule.Kind() == trigger.InjectData || rule.Kind() == trigger.RunCommand) {
			return false
		}
		return rule.AppliesTo(session.host.Label, session.host.Group)
	}
	t.screen.SetOutputLine(func(line string, id uint64) {
		checkGeneration()
		if e := t.expect; e != nil {
			e.observeLine(line)
		}
		if state.triggers.armed {
			t.triggers.Observe(line, id, true, now, state.triggers.rules, usable)
		}
	})
	t.writeRemote(data, now)
	t.screen.SetOutputLine(nil)
	checkGeneration()
	if state.triggers.armed && !t.screen.Modes().AltScreen {
		if line, id, ok := t.screen.LiveLineText(trigger.MaxLine); ok {
			t.triggers.Observe(line, id, false, now, state.triggers.rules, usable)
		}
	}
}

func (state *State) runTriggers(session *Session) {
	t := session.term
	if t == nil {
		return
	}
	if t.telnetLogin != nil || t.telnetLoginHandled {
		t.triggers.ClearPending()
		return
	}
	if state.appAccessBlocked() || t.shell == nil || t.ended || t.screen.Modes().AltScreen || session.transfer.ownsRead || t.transferHoldsInput {
		t.triggers.ClearPending()
		return
	}
	// Integration may still be writing its setup command. Defer the actual
	// write until it finishes, without adding automatic input to its secret queue.
	if t.injection.holding() {
		return
	}
	t.triggers.Drain(state.now(), func(match trigger.Match) {
		rule := match.Rule
		if !rule.Enabled || !slices.Contains(state.triggers.rules, rule) || !rule.AppliesTo(session.host.Label, session.host.Group) {
			return
		}
		value := ""
		if rule.Kind().NeedsParameter() {
			var result vaultResult
			value, result = state.vaultSecret(triggerSecretName(rule))
			if result != vaultFound {
				state.triggerActionFailed(rule, nil)
				return
			}
		}
		if err := state.performTriggerAction(session, match, value); err != nil {
			state.triggerActionFailed(rule, err)
			return
		}
		state.status = fmt.Sprintf(state.messages.Triggers.SentFmt, rule.Name)
	})
}

func (state *State) requestTriggerFrames(canvas *gfx.Canvas) {
	for index := range state.sessions {
		t := state.sessions[index].term
		if t == nil || t.shell == nil || t.ended || state.appAccessBlocked() || state.sessions[index].transfer.ownsRead || t.transferHoldsInput || t.telnetLogin != nil || t.telnetLoginHandled {
			continue
		}
		// Integration already schedules its own completion/timeout wake.
		if t.injection.holding() {
			continue
		}
		if wait, pending := t.triggers.Wait(state.now()); pending {
			canvas.RequestFrameIn(wait)
		}
	}
}
