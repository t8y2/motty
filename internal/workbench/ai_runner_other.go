//go:build !js

package workbench

import (
	"context"

	"motty/internal/ai/agent"
	"motty/internal/ai/llm"
	"motty/internal/ai/store"
)

// aiRunAgent runs the assistant loop in this process, as the desktop app does.
func (state *State) aiRunAgent(ctx context.Context, config agent.Config, history []llm.Message, sent string, _ store.Provider, _ *aiRun, emit func(agent.Event)) ([]llm.Message, error) {
	return agent.Run(ctx, config, history, sent, emit)
}
