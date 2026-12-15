package workbench

import (
	"context"
	"slices"
	"strings"
	"time"

	"motty/internal/ai/cli"
)

// aiSessionTitleTarget is one provider-side session to rename and the CLI
// configuration that owns it.
type aiSessionTitleTarget struct {
	kind      string
	path      string
	sessionID string
}

// aiSessionTitleTarget resolves the configured executable for a recorded
// provider-side session. The provider record can be gone after an edit; the
// CLI kind's automatic lookup still finds a default install.
func (state *State) aiSessionTitleTarget(providerID, providerKind, sessionID string) aiSessionTitleTarget {
	path := ""
	if provider, ok := state.aiProviderByID(providerID); ok {
		path = provider.CLIPath
	} else {
		for _, provider := range state.ai.providers {
			if provider.Kind == providerKind {
				path = provider.CLIPath
				break
			}
		}
	}
	return aiSessionTitleTarget{kind: providerKind, path: path, sessionID: sessionID}
}

// queueExternalSessionTitleSync renames provider-side sessions in the
// background, ordered after any earlier rename so the newest title wins.
func (state *State) queueExternalSessionTitleSync(targets []aiSessionTitleTarget, title string) {
	title = strings.TrimSpace(title)
	if title == "" || len(targets) == 0 {
		return
	}
	filtered := make([]aiSessionTitleTarget, 0, len(targets))
	for _, target := range targets {
		if cli.SupportsSessionTitle(target.kind) && target.sessionID != "" {
			filtered = append(filtered, target)
		}
	}
	if len(filtered) == 0 {
		return
	}
	targets = slices.Clone(filtered)
	prev := state.ai.sessionTitleSync
	done := make(chan struct{})
	state.ai.sessionTitleSync = done
	go func() {
		if prev != nil {
			<-prev
		}
		defer close(done)
		for _, target := range targets {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			_ = cli.RenameSession(ctx, target.kind, target.path, target.sessionID, title)
			cancel()
		}
	}()
}

// syncExternalSessionTitles updates the provider-side sessions one run created
// for a conversation.
func (state *State) syncExternalSessionTitles(providerID, providerKind string, sessionIDs []string, title string) {
	targets := make([]aiSessionTitleTarget, 0, len(sessionIDs))
	for _, sessionID := range sessionIDs {
		targets = append(targets, state.aiSessionTitleTarget(providerID, providerKind, sessionID))
	}
	state.queueExternalSessionTitleSync(targets, title)
}

// conversationSessionTitleTargets resolves every provider-side session
// recorded for a saved conversation.
func (state *State) conversationSessionTitleTargets(conversationID int64) []aiSessionTitleTarget {
	if state.ai.store == nil {
		return nil
	}
	sessions, err := state.ai.store.ConversationSessions(conversationID)
	if err != nil {
		return nil
	}
	targets := make([]aiSessionTitleTarget, 0, len(sessions))
	for _, session := range sessions {
		targets = append(targets, state.aiSessionTitleTarget(session.ProviderID, session.ProviderKind, session.SessionID))
	}
	return targets
}
