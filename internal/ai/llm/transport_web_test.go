//go:build js && wasm

package llm

import (
	"encoding/json"
	"syscall/js"
	"testing"
)

func TestRelayTransportProviderProxy(t *testing.T) {
	global := js.Global()
	location, fetch := global.Get("location"), global.Get("fetch")
	if location.IsUndefined() {
		global.Set("location", map[string]any{"origin": "http://localhost"})
		defer global.Delete("location")
	}
	defer global.Set("fetch", fetch)
	var payload string
	fake := js.FuncOf(func(_ js.Value, args []js.Value) any {
		payload = args[1].Get("body").String()
		response := map[string]any{"status": 200, "headers": global.Get("Headers").New(), "body": nil}
		return global.Get("Promise").Call("resolve", response)
	})
	defer fake.Release()
	global.Set("fetch", fake)
	cfg := Config{ProxyURL: "socks5://test@localhost:1080", ProxyPassword: "test-password"}
	for _, c := range []Config{cfg, {}, {ProxyPassword: "unused"}} {
		res, err := NewHTTPClient(c).Post("https://provider.invalid/v1/chat/completions", "application/json", nil)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		var wire map[string]any
		if err := json.Unmarshal([]byte(payload), &wire); err != nil {
			t.Fatal(err)
		}
		if c.ProxyURL != "" {
			if wire["proxyUrl"] != cfg.ProxyURL || wire["proxyPassword"] != cfg.ProxyPassword {
				t.Fatal("provider proxy missing from relay request")
			}
		} else if wire["proxyUrl"] != nil || wire["proxyPassword"] != nil {
			t.Fatal("unexpected proxy credentials")
		}
	}
}
