//go:build !js

package llm

import "net/http"

// platformClient names the platform's provider transport. A native app talks to
// providers directly, so it supplies none and the client follows the provider's
// proxy settings.
func platformClient(Config) *http.Client { return nil }
