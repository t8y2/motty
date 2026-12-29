package workbench

import (
	"context"

	"motty/internal/ai/agent"
	"motty/internal/ai/store"
)

func aiRemoteProvider(provider store.Provider) agent.RemoteProvider {
	return agent.RemoteProvider{
		ID: provider.ID, Kind: provider.Kind, BaseURL: provider.BaseURL,
		ModelsURL: provider.ModelsURL, APIKey: provider.APIKey,
		ProxyURL: provider.ProxyURL, ProxyPassword: provider.ProxyPassword,
		AuthStyle: provider.AuthStyle, APIFormat: provider.APIFormat,
		HeaderName: provider.HeaderName, HeaderValue: provider.HeaderValue,
	}
}

// A declined switch still needs a reply. Stopping the whole run closes
// the socket instead, possibly while the decision or send is in progress.
func (run *aiRun) replyToRelayRetry(ctx context.Context, message agent.RemoteServerMessage, send func(agent.RemoteClientMessage) error) error {
	reply := agent.RemoteClientMessage{Type: "retry_result", ID: message.ID}
	if run.decideRoute != nil && message.Failure != nil {
		v := run.decideRoute(ctx, *message.Failure, message.Partial)
		if v.provider != nil {
			reply.Retry = &agent.RemoteRetry{Provider: aiRemoteProvider(v.keyed), Model: v.model, ReasoningEffort: v.effort}
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	err := send(reply)
	if ctx.Err() != nil {
		return nil
	}
	return err
}
