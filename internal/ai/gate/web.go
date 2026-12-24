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
		if denied := g.allowWeb(ctx, name, summary); denied != nil {
			return *denied
		}
		value, err = b.WebSearch(ctx, a)
	case tools.NameWebFetch:
		a, e := tools.DecodeWebFetch(raw)
		if e != nil {
			return failure(e)
		}
		summary = "fetch: " + a.URL
		if denied := g.allowWeb(ctx, name, summary); denied != nil {
			return *denied
		}
		value, err = b.WebFetch(ctx, a)
	}
	if err != nil {
		return failure(err)
	}
	return Result{Text: value}
}

// allowWeb asks once for the request's web access; approving the first call
// covers every later search or fetch in the same request. A declined or
// invalid call records nothing, and a fresh request has a fresh Consent.
func (g Gate) allowWeb(ctx context.Context, name, summary string) *Result {
	if g.Consent.webAllowed() {
		return nil
	}
	assessment := risk.Assessment{Level: risk.Medium, Reasons: []string{
		"Sends this request from your computer to the public internet; the SSH host is not contacted.",
		"Approving also allows later web searches and page reads in this request without asking.",
	}}
	if denied := g.askAs(ctx, true, name, tools.Read, "", summary, assessment); denied != nil {
		return denied
	}
	g.Consent.allowWeb()
	return nil
}
