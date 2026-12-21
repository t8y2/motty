package workbench

import (
	"testing"

	"motty/internal/sshconn"
)

// A host catalog from elsewhere (including AI agent import) must not run a
// local ProxyCommand until the user reviews and saves it on this computer.
func TestAnImportedCatalogProxyCommandRequiresConfirmation(t *testing.T) {
	state := newTestState(t, Options{})
	raw := []byte(`{
		"format": "motty-host-catalog",
		"version": 1,
		"hosts": [
			{
				"label": "Bastion Command",
				"address": "bastion.example",
				"user": "ops",
				"proxy": {
					"kind": "command",
					"address": "cloudflared access ssh --hostname %h"
				}
			},
			{
				"label": "SOCKS Host",
				"address": "app.example",
				"user": "ops",
				"proxy": {
					"kind": "socks5",
					"address": "127.0.0.1:1080"
				}
			}
		]
	}`)
	document, err := parsePlainHostCatalog(raw)
	if err != nil {
		t.Fatalf("parsePlainHostCatalog: %v", err)
	}
	added, duplicates := state.applyHostCatalog(document)
	if added != 2 || duplicates != 0 || len(state.hosts) != 2 {
		t.Fatalf("applyHostCatalog = (%d, %d), hosts=%d", added, duplicates, len(state.hosts))
	}

	cmdHost := state.hosts[0]
	if cmdHost.Proxy == nil || cmdHost.Proxy.kind != sshconn.ProxyCommand || cmdHost.Proxy.address != "cloudflared access ssh --hostname %h" {
		t.Fatalf("imported command proxy = %+v", cmdHost.Proxy)
	}
	if !cmdHost.Proxy.unconfirmed {
		t.Fatal("imported ProxyCommand was not marked unconfirmed")
	}
	resolved := state.proxyForHost(cmdHost)
	if resolved == nil || resolved.Err == nil {
		t.Fatalf("unconfirmed imported ProxyCommand was allowed to dial: %+v", resolved)
	}

	// Non-command proxies (SOCKS5 / HTTP) remain usable without confirmation.
	socksHost := state.hosts[1]
	if socksHost.Proxy == nil || socksHost.Proxy.kind != sshconn.ProxySOCKS5 || socksHost.Proxy.unconfirmed {
		t.Fatalf("imported SOCKS5 proxy = %+v", socksHost.Proxy)
	}
	if resolvedSocks := state.proxyForHost(socksHost); resolvedSocks == nil || resolvedSocks.Err != nil {
		t.Fatalf("imported SOCKS5 proxy was unexpectedly blocked: %+v", resolvedSocks)
	}

	// Local state persistence on this device still preserves user-approved commands.
	approved := Host{
		Protocol: protocolSSH,
		Proxy:    &outboundProxy{kind: sshconn.ProxyCommand, address: "cloudflared access ssh --hostname %h"},
	}
	var restored Host
	if !restored.applyTransport(approved.transport()) || restored.Proxy == nil || restored.Proxy.unconfirmed {
		t.Fatalf("locally saved approved ProxyCommand lost confirmation: %+v", restored.Proxy)
	}
}

func TestAnImportedCatalogProxyProfileCommandRequiresConfirmation(t *testing.T) {
	state := newTestState(t, Options{})
	raw := []byte(`{
		"format": "motty-host-catalog",
		"version": 5,
		"hosts": [
			{
				"label": "Profiled Host",
				"address": "srv.example",
				"user": "ops",
				"proxy_profile": "prof_cmd"
			}
		],
		"proxy_profiles": [
			{
				"id": "prof_cmd",
				"name": "Corp Command",
				"kind": "command",
				"address": "cloudflared access ssh --hostname %h"
			}
		]
	}`)
	document, err := parseHostCatalogDocument(raw)
	if err != nil {
		t.Fatalf("parseHostCatalogDocument: %v", err)
	}
	added, duplicates, err := state.applyHostCatalogWithSecrets(document)
	if err != nil || added != 1 || duplicates != 0 {
		t.Fatalf("applyHostCatalogWithSecrets = (%d, %d, %v)", added, duplicates, err)
	}
	profile, ok := state.proxyProfileByID("prof_cmd")
	if !ok || profile.Kind != sshconn.ProxyCommand || profile.commandConfirmed {
		t.Fatalf("imported proxy profile = %+v (ok=%v), want unconfirmed ProxyCommand", profile, ok)
	}
	if resolved := state.proxyForHost(state.hosts[0]); resolved == nil || resolved.Err == nil {
		t.Fatalf("unconfirmed imported proxy profile command was allowed to dial: %+v", resolved)
	}
}
