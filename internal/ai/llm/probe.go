package llm

import (
	"context"
	"net/http"
)

// ProbeJSON posts a model probe using the same credentials, redirect policy
// and error redaction as normal provider requests.
func ProbeJSON(ctx context.Context, cfg Config, endpoint string, body []byte) error {
	b := newBase(cfg, endpoint)
	resp, err := b.do(ctx, http.MethodPost, endpoint, body, func(r *http.Request) {
		r.Header.Set("Content-Type", "application/json")
		if b.key != "" {
			r.Header.Set("Authorization", "Bearer "+b.key)
		}
		b.extraHeader(r)
	})
	if err != nil {
		return err
	}
	return resp.Body.Close()
}
