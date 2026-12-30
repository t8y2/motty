package workbench

import (
	"encoding/json"
	"slices"
	"testing"

	"motty/internal/ai/store"
	"motty/internal/configstore"

	"github.com/vivaui/viva/text"
)

const aiHeaderTestValue = "tenant-secret-value"

func TestAIHeaderValuesSurviveSyncAndRestore(t *testing.T) {
	for _, source := range []string{"sync", "restore"} {
		t.Run(source, func(t *testing.T) {
			state, _ := panelState(t, quietModel{})
			entry := savedAIProvider{
				ID: "provider", Name: "Gateway", Kind: store.KindOpenAI,
				BaseURL: "https://example.test", Headers: []string{"X-Tenant"},
				HasHeaderValues: true,
			}
			switch source {
			case "sync":
				state.importAIProviderCollections(&[]savedAIProvider{entry}, nil)
			case "restore":
				data, err := json.Marshal(entry)
				if err != nil {
					t.Fatal(err)
				}
				payload, err := json.Marshal(recordPayload{Data: data})
				if err != nil {
					t.Fatal(err)
				}
				db, err := state.aiStore()
				if err != nil {
					t.Fatal(err)
				}
				key := configstore.Key{Kind: kindAIProvider, ID: entry.ID}
				state.pauseSave++
				state.setBase(&configBase{payloads: map[configstore.Key][]byte{key: payload}})
				state.adoptRecordedProviders(db)
				state.reloadAI()
				state.pauseSave--
			}
			provider, ok := state.aiProviderByID(entry.ID)
			if !ok || !provider.HasHeaderValues {
				t.Fatalf("provider found=%v, header credential flag=%v", ok, provider.HasHeaderValues)
			}
			if _, ready := state.aiKeyedProvider(provider, nil); ready {
				t.Fatal("provider is available before its header credential is present")
			}
			if _, ready := state.aiKeyedProvider(provider, func() {}); ready {
				t.Fatal("interactive request is allowed without its header credential")
			}
			setAIHeaderTestSecret(t, state, provider.ID, []store.ProviderHeader{{Name: "x-tenant", Value: aiHeaderTestValue}})
			keyed, ready := state.aiKeyedProvider(provider, nil)
			if !ready || len(keyed.Headers) != 1 || keyed.Headers[0].Value != aiHeaderTestValue {
				t.Fatal("provider did not recover the saved header credential")
			}
			if provider.Headers[0].Value != "" {
				t.Fatal("loading a credential modified the cached provider record")
			}
		})
	}
}

func TestAIHeaderFormPreservesUnreadValues(t *testing.T) {
	state, _ := panelState(t, quietModel{})
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	provider := store.Provider{
		ID: "provider", Name: "Gateway", Kind: store.KindOpenAI, BaseURL: "https://example.test",
		Headers: []store.ProviderHeader{{Name: "X-Tenant"}}, HasHeaderValues: true,
	}
	if err := db.SaveProvider(provider); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	setAIHeaderTestSecret(t, state, provider.ID, []store.ProviderHeader{{Name: "X-Tenant", Value: aiHeaderTestValue}})
	opened := state.secrets.vault
	state.secrets.vault = nil
	state.aiOpenProviderForm(provider.ID)
	cfg := &state.ai.cfg
	if len(cfg.headers) != 1 || cfg.headers[0].value.String() != "" {
		t.Fatal("expected the unread header to have an empty field")
	}
	state.secrets.vault = opened
	cfg.name.SetSelection(text.Range{End: cfg.name.RuneCount()})
	cfg.name.Insert("Renamed")
	state.aiSubmitProvider()
	saved, ok := state.aiProviderByID(provider.ID)
	if !ok || saved.Name != "Renamed" {
		t.Fatalf("rename failed: %s", cfg.formErr)
	}
	keyed, ready := state.aiKeyedProvider(saved, nil)
	if !ready || !slices.Equal(keyed.Headers, []store.ProviderHeader{{Name: "X-Tenant", Value: aiHeaderTestValue}}) {
		t.Fatal("renaming the provider overwrote its unread credential")
	}

	state.secrets.vault = nil
	state.aiOpenProviderForm(provider.ID)
	cfg.headers = append(cfg.headers, state.aiNewHeaderRow("X-Route", "backup"))
	state.secrets.vault = opened
	state.aiSubmitProvider()
	saved, _ = state.aiProviderByID(provider.ID)
	keyed, ready = state.aiKeyedProvider(saved, nil)
	if !ready || !slices.Equal(keyed.Headers, []store.ProviderHeader{
		{Name: "X-Tenant", Value: aiHeaderTestValue}, {Name: "X-Route", Value: "backup"},
	}) {
		t.Fatalf("adding a header lost the original credential: %s", cfg.formErr)
	}

	state.aiOpenProviderForm(provider.ID)
	cfg.headers[0].value.SetSelection(text.Range{End: cfg.headers[0].value.RuneCount()})
	cfg.headers[0].value.Paste("")
	state.aiSubmitProvider()
	if cfg.dialog != aiDialogNone {
		t.Fatalf("explicit empty header was rejected: %s", cfg.formErr)
	}
	saved, _ = state.aiProviderByID(provider.ID)
	keyed, ready = state.aiKeyedProvider(saved, nil)
	if !ready || !slices.Equal(keyed.Headers, []store.ProviderHeader{{Name: "X-Tenant"}, {Name: "X-Route", Value: "backup"}}) {
		t.Fatal("explicitly empty header was not saved")
	}
}

func setAIHeaderTestSecret(t *testing.T, state *State, providerID string, headers []store.ProviderHeader) {
	t.Helper()
	raw, err := json.Marshal(headers)
	if err != nil {
		t.Fatal(err)
	}
	if state.secrets.vault == nil {
		t.Fatal("test vault is unavailable")
	}
	if err := state.secrets.vault.Set(aiHeaderValuesSecretName(providerID), string(raw)); err != nil {
		t.Fatal(err)
	}
}
