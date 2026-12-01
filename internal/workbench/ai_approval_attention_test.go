package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
)

// The first approval is the one that has to reach a user who is looking at
// another application. A question queued behind it does not restart the
// desktop's flash or bounce.
func TestApprovalQueueAsksForAttentionOnce(t *testing.T) {
	state := newTestState(t, Options{})
	requests := 0
	state.options.RequestAttention = func() { requests++ }

	state.aiQueueApproval(&aiApproval{reply: make(chan aiAnswer, 1)})
	if requests != 1 {
		t.Fatalf("the first approval asked for attention %d times, want 1", requests)
	}

	state.aiQueueApproval(&aiApproval{reply: make(chan aiAnswer, 1)})
	if requests != 1 {
		t.Fatalf("a queued approval asked again: %d", requests)
	}
}

// An approval that appeared while the window was active still needs the
// desktop's reminder if the user switches away before answering it.
func TestLosingFocusWithAWaitingApprovalAsksForAttention(t *testing.T) {
	state := newTestState(t, Options{})
	requests := 0
	state.options.RequestAttention = func() { requests++ }
	state.ai.approvals = append(state.ai.approvals, &aiApproval{reply: make(chan aiAnswer, 1)})

	config := state.WindowConfig(app.Config{})
	config.OnDeactivate()
	if requests != 1 {
		t.Fatalf("losing focus with a waiting approval asked %d times, want 1", requests)
	}

	state.ai.approvals = nil
	config.OnDeactivate()
	if requests != 1 {
		t.Fatalf("losing focus with no waiting approval asked again: %d", requests)
	}
}
