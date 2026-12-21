package gate

import (
	"context"
	"encoding/json"

	"motty/internal/ai/risk"
	"motty/internal/ai/tools"
)

type WebBackend interface {
	WebSearch(context.Context, tools.WebSearchArgs) (string, error)
	WebFetch(context.Context, tools.WebFetchArgs) (string, error)
}

func (g Gate) runWebTool(ctx context.Context, name string, raw json.RawMessage) Result {
	b, ok := g.Backend.(WebBackend)
	if !g.WebEnabled || !ok {
		return Result{Text: "local web tools are unavailable", IsError: true}
	}
	var value, summary string
	var err error
	switch name {
	case tools.NameWebSearch:
		a, e := tools.DecodeWebSearch(raw)
		if e != nil {
			return failure(e)
		}
		summary = "search: " + a.Query
		if denied := g.askAs(ctx, true, name, tools.Read, "", summary, risk.Assessment{Level: risk.Medium, Reasons: []string{"Sends this request from your computer to the public internet; the SSH host is not contacted."}}); denied != nil {
			return *denied
		}
		value, err = b.WebSearch(ctx, a)
	case tools.NameWebFetch:
		a, e := tools.DecodeWebFetch(raw)
		if e != nil {
			return failure(e)
		}
		summary = "fetch: " + a.URL
		if denied := g.askAs(ctx, true, name, tools.Read, "", summary, risk.Assessment{Level: risk.Medium, Reasons: []string{"Sends this request from your computer to the public internet; the SSH host is not contacted."}}); denied != nil {
			return *denied
		}
		value, err = b.WebFetch(ctx, a)
	}
	if err != nil {
		return failure(err)
	}
	return Result{Text: value}
}
