package workbench

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/vivaui/viva/app/proxy"
	"github.com/vivaui/viva/gfx"
	"motty/internal/update"
)

func TestUpdateProxyRetryInDialog(t *testing.T) {
	options := testOptions(t)
	calls := make(chan *http.Client, 3)
	options.CheckUpdate = func(client *http.Client) (update.Release, error) {
		calls <- client
		if client == nil {
			return update.Release{}, fmt.Errorf("lookup: %w", proxy.ErrUnavailable)
		}
		return update.Release{}, update.ErrNoRelease
	}
	state := newTestState(t, options)
	state.modal = modalUpdate
	state.changeUpdateSource()
	waitUntil(t, state, "source check", func() bool { return !state.update.checking })
	if len(calls) != 1 || <-calls != nil || !state.update.proxyFailed {
		t.Fatal("first attempt must use the system policy")
	}
	canvas, texts := paintedTexts(state)
	if _, ok := canvas.HitBounds(hitSettingsUpdateDirectRetry); !ok || !contains(texts, state.messages.Tools.GeneralUpdateDirectRetry) {
		t.Fatal("dialog describes a retry without offering it")
	}
	if len(calls) != 0 {
		t.Fatal("retried without consent")
	}
	state.updateKey(gfx.KeyEvent{Target: hitSettingsUpdateDirectRetry, Key: gfx.KeyEnter})
	waitUntil(t, state, "direct check", func() bool { return !state.update.checking })
	if len(calls) != 1 {
		t.Fatal("missing or duplicate retry")
	}
	client := <-calls
	if client == nil || client.Transport.(*http.Transport).Proxy != nil || state.modal != modalUpdate || state.update.proxyFailed {
		t.Fatal("retry did not stay direct and in the current dialog")
	}
	state.clickUpdateDialog(hitSettingsUpdateDirectRetry)
	if state.update.checking {
		t.Fatal("stale action started another direct check")
	}
	state.checkForUpdates(false)
	waitUntil(t, state, "automatic check", func() bool { return !state.update.checking })
	if len(calls) != 1 || <-calls != nil || state.update.proxyFailed {
		t.Fatal("automatic check must use system policy and not offer a direct retry")
	}
}
