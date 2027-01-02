package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func openTemp(t testing.TB) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sub", "ai.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path
}

// TestProviderAutoModels covers the discovery switch end to end: new
// providers start with discovery on, the setter persists, a later SaveProvider
// keeps the user's choice, and a database from before version 17 upgrades
// with discovery on.
func TestProviderAutoModels(t *testing.T) {
	s, _ := openTemp(t)
	if err := s.SaveProvider(Provider{ID: "p", Name: "P", Kind: KindOpenAI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	providers, err := s.Providers()
	if err != nil {
		t.Fatal(err)
	}
	if len(providers) != 1 || !providers[0].AutoModels {
		t.Fatalf("a new provider should discover models: %+v, %v", providers, err)
	}
	if err := s.SetProviderAutoModels("p", false); err != nil {
		t.Fatal(err)
	}
	// A plain save from a stale record must not flip the choice back on.
	if err := s.SaveProvider(Provider{ID: "p", Name: "P", Kind: KindOpenAI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	providers, err = s.Providers()
	if err != nil {
		t.Fatal(err)
	}
	if providers[0].AutoModels {
		t.Fatal("SaveProvider must keep auto_models off")
	}
	if err := s.SetProviderAutoModels("missing", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown provider = %v, want ErrNotFound", err)
	}
	s.Close()

	// A pre-version-17 database has no auto_models column; opening it must
	// migrate with discovery on, the historical behavior.
	old := filepath.Join(t.TempDir(), "v15.db")
	db, err := sql.Open("sqlite", old)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(strings.Join(migrations[:15], "\n") + `
		INSERT INTO providers(id,name,kind,base_url,api_key,enabled) VALUES('old','Old','openai','https://x','',1);
		PRAGMA user_version=15;`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	migrated, err := Open(old)
	if err != nil {
		t.Fatal(err)
	}
	defer migrated.Close()
	providers, err = migrated.Providers()
	if err != nil {
		t.Fatal(err)
	}
	if len(providers) != 1 || !providers[0].AutoModels {
		t.Fatalf("a migrated provider should discover models: %+v, %v", providers, err)
	}
}

// TestDiscoveryMigrationsFollowHeaders covers the path a database shipped with
// the custom request headers takes: it stops at version 16, which already has
// the header columns, and the discovery migrations are numbered after it. The
// upgrade must add the switch, the exclusions and the revision without losing
// the header data the row already carries.
func TestDiscoveryMigrationsFollowHeaders(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v16.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(strings.Join(migrations[:16], "\n") + `
		INSERT INTO providers(id,name,kind,base_url,api_key,enabled,headers,has_header_values) VALUES('p','P','openai','https://x','',1,'["X-Tenant"]',1);
		PRAGMA user_version=16;`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	migrated, err := Open(path)
	if err != nil {
		t.Fatalf("opening a version 16 database: %v", err)
	}
	defer migrated.Close()
	providers, err := migrated.Providers()
	if err != nil {
		t.Fatal(err)
	}
	if len(providers) != 1 {
		t.Fatalf("providers = %+v", providers)
	}
	if !providers[0].AutoModels || !providers[0].HasHeaderValues || len(providers[0].Headers) != 1 || providers[0].Headers[0].Name != "X-Tenant" {
		t.Fatalf("provider after the upgrade = %+v", providers[0])
	}
}

// TestExcludeModelAndClearModels covers the exclusion tombstones and
// clear-all: excluding removes the row and keeps the name out of later
// catalogs, clearing wipes rows, exclusions and selection, stamps the refresh
// time so the list stays empty until a manual refresh, and a CLI provider
// keeps its built-in default row.
func TestExcludeModelAndClearModels(t *testing.T) {
	s, _ := openTemp(t)
	if err := s.SaveProvider(Provider{ID: "p", Name: "P", Kind: KindOpenAI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	models := []Model{
		{ProviderID: "p", Name: "found", Enabled: true, Discovered: true},
		{ProviderID: "p", Name: "hand", Enabled: true, Manual: true},
	}
	if err := s.SaveModels("p", models); err != nil {
		t.Fatal(err)
	}
	// Excluding a discovered row removes it and remembers the name.
	if err := s.ExcludeModel("p", "found"); err != nil {
		t.Fatalf("exclude discovered: %v", err)
	}
	if err := s.ExcludeModel("p", "found"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second exclude = %v, want ErrNotFound", err)
	}
	excluded, err := s.ModelExclusions("p")
	if err != nil || !excluded["found"] || len(excluded) != 1 {
		t.Fatalf("exclusions = %v, %v", excluded, err)
	}
	// A manual row excludes too, and unexcluding forgets the name.
	if err := s.ExcludeModel("p", "hand"); err != nil {
		t.Fatal(err)
	}
	if err := s.UnexcludeModel("p", "hand"); err != nil {
		t.Fatal(err)
	}
	if excluded, err = s.ModelExclusions("p"); err != nil || excluded["hand"] || !excluded["found"] {
		t.Fatalf("after unexclude = %v, %v", excluded, err)
	}

	if err := s.SaveModels("p", models); err != nil {
		t.Fatal(err)
	}
	if err := s.SetProviderModel("p", "hand"); err != nil {
		t.Fatal(err)
	}
	removed, err := s.ClearModels("p")
	if err != nil || removed != 2 {
		t.Fatalf("clear = %d, %v; want 2 rows", removed, err)
	}
	if excluded, err = s.ModelExclusions("p"); err != nil || len(excluded) != 0 {
		t.Fatalf("clear must wipe exclusions: %v, %v", excluded, err)
	}
	list, err := s.Models()
	if err != nil || len(list) != 0 {
		t.Fatalf("models after clear = %+v, %v", list, err)
	}
	providers, err := s.Providers()
	if err != nil {
		t.Fatal(err)
	}
	if providers[0].ModelsRefreshedAt.IsZero() {
		t.Fatal("clearing must stamp the refresh time")
	}
	if _, name, ok, err := s.DefaultModel(); err != nil || ok && name != "" {
		t.Fatalf("selection survived clear: %q %v %v", name, ok, err)
	}

	// A CLI provider keeps its built-in default row through clear-all.
	if err := s.SaveProvider(Provider{ID: "codex", Name: "Codex", Kind: KindCodexCLI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClearModels("codex"); err != nil {
		t.Fatal(err)
	}
	list, err = s.Models()
	if err != nil {
		t.Fatal(err)
	}
	kept := false
	for _, m := range list {
		if m.ProviderID == "codex" && m.Name == "default" {
			kept = true
		}
	}
	if !kept {
		t.Fatalf("CLI default row did not survive clear: %+v", list)
	}
}

// TestSaveModelCatalogAtRevisionFences covers the catalog revision: a
// discovery writes while its provider still has discovery on and the revision
// it started from holds, and its late result is dropped after another writer
// cleared the catalog or edited the connection. Discovery switched off
// refuses the write as discovery off.
func TestSaveModelCatalogAtRevisionFences(t *testing.T) {
	s, _ := openTemp(t)
	if err := s.SaveProvider(Provider{ID: "p", Name: "P", Kind: KindOpenAI, BaseURL: "https://x", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	models := []Model{{ProviderID: "p", Name: "found", Enabled: true, Discovered: true}}
	fence, err := s.DiscoveryFence("p")
	if err != nil {
		t.Fatal(err)
	}
	if !fence.On {
		t.Fatal("a new provider does not report discovery on")
	}
	start := fence.Revision
	if err := s.SaveModelCatalogAtRevision("p", models, time.Now(), start); err != nil {
		t.Fatalf("write at the revision the fetch started from: %v", err)
	}

	// Clearing the catalog moves the revision, so the earlier fetch cannot
	// refill the list it emptied; a refresh started after the clear can.
	if _, err := s.ClearModels("p"); err != nil {
		t.Fatal(err)
	}
	cleared, err := s.DiscoveryFence("p")
	if err != nil {
		t.Fatal(err)
	}
	if cleared.Revision == start {
		t.Fatalf("clearing left the revision at %d", start)
	}
	if err := s.SaveModelCatalogAtRevision("p", models, time.Now(), start); !errors.Is(err, ErrCatalogSuperseded) {
		t.Fatalf("late write after clear = %v, want ErrCatalogSuperseded", err)
	}
	if list, err := s.Models(); err != nil || len(list) != 0 {
		t.Fatalf("a stale result refilled the cleared catalog: %+v, %v", list, err)
	}
	if err := s.SaveModelCatalogAtRevision("p", models, time.Now(), cleared.Revision); err != nil {
		t.Fatalf("write at the revision after clear: %v", err)
	}

	// A connection edit moves the revision as well: the old address' result is
	// not the catalog of the new one.
	edited, err := s.DiscoveryFence("p")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateProviderConnection(Provider{ID: "p", Name: "P", Kind: KindOpenAI, BaseURL: "https://y", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if moved, err := s.DiscoveryFence("p"); err != nil || moved.Revision == edited.Revision {
		t.Fatalf("revision after a connection edit = %d, %v; want it to move from %d", moved.Revision, err, edited.Revision)
	}
	if err := s.SaveModelCatalogAtRevision("p", models, time.Now(), edited.Revision); !errors.Is(err, ErrCatalogSuperseded) {
		t.Fatalf("write across a connection edit = %v, want ErrCatalogSuperseded", err)
	}

	// Discovery turned off by another window refuses the write even when the
	// revision still matches, and the fence reports it off, so a dispatch
	// reads both from the same row.
	fresh, err := s.DiscoveryFence("p")
	if err != nil {
		t.Fatal(err)
	}
	if !fresh.On {
		t.Fatal("the fence reports discovery off before it was turned off")
	}
	if err := s.SetProviderAutoModels("p", false); err != nil {
		t.Fatal(err)
	}
	if off, err := s.DiscoveryFence("p"); err != nil || off.On || off.Revision != fresh.Revision {
		t.Fatalf("fence after discovery off = %+v, %v; want off at revision %d", off, err, fresh.Revision)
	}
	if err := s.SaveModelCatalogAtRevision("p", models, time.Now(), fresh.Revision); !errors.Is(err, ErrDiscoveryOff) {
		t.Fatalf("write with discovery off = %v, want ErrDiscoveryOff", err)
	}
	if list, err := s.Models(); err != nil || len(list) != 1 {
		t.Fatalf("catalog after a refused write = %+v, %v; want the rows the edit left", list, err)
	}
	// The unfenced save keeps working with discovery off on purpose: imports,
	// sync records and models added by hand do not come from discovery.
	if err := s.SaveModels("p", models); err != nil {
		t.Fatalf("unfenced save with discovery off: %v", err)
	}
	if _, err := s.DiscoveryFence("missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("fence of an unknown provider = %v, want ErrNotFound", err)
	}
}

// TestSaveDiscoveredCatalogMergesStoredState: the merge runs inside the write
// transaction and sees the provider's rows, exclusions and selection as they
// are stored at that moment, so edits made while a discovery ran — a row
// excluded, a row added by hand, another model selected — are merged with
// instead of overwritten and none of them fences the result off. Discovery
// off, a clear and a connection edit do.
func TestSaveDiscoveredCatalogMergesStoredState(t *testing.T) {
	s, _ := openTemp(t)
	if err := s.SaveProvider(Provider{ID: "p", Name: "P", Kind: KindOpenAI, BaseURL: "https://x", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveModels("p", []Model{
		{ProviderID: "p", Name: "gpt-4o", Enabled: true, Discovered: true},
		{ProviderID: "p", Name: "gone", Enabled: true, Discovered: true},
	}); err != nil {
		t.Fatal(err)
	}
	fence, err := s.DiscoveryFence("p")
	if err != nil {
		t.Fatal(err)
	}
	start := fence.Revision
	// Edits while the request is in flight: a row is excluded, a row is added
	// by hand and another model is selected. None of them moves the revision.
	if err := s.ExcludeModel("p", "gone"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveModels("p", []Model{
		{ProviderID: "p", Name: "gpt-4o", Enabled: true, Discovered: true},
		{ProviderID: "p", Name: "hand", Enabled: true, Manual: true},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetProviderModel("p", "hand"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetModelEnabled("p", "gpt-4o", false); err != nil {
		t.Fatal(err)
	}
	if now, err := s.DiscoveryFence("p"); err != nil || now.Revision != start {
		t.Fatalf("revision after row edits = %d, %v; want it to stay at %d", now.Revision, err, start)
	}

	var saw DiscoveredCatalog
	merged, err := s.SaveDiscoveredCatalog("p", start, time.Now(), func(stored DiscoveredCatalog) []Model {
		saw = stored
		out := append([]Model{}, stored.Rows...)
		out = append(out, Model{ProviderID: "p", Name: "found", Enabled: true, Discovered: true})
		return out
	})
	if err != nil {
		t.Fatalf("a discovery write over row edits: %v", err)
	}
	rows := map[string]Model{}
	for _, row := range saw.Rows {
		rows[row.Name] = row
	}
	if len(rows) != 2 || rows["gpt-4o"].Enabled || !rows["hand"].Manual {
		t.Fatalf("the merge did not see the stored rows: %+v", saw.Rows)
	}
	if !saw.Excluded["gone"] {
		t.Fatalf("the merge did not see the exclusion: %v", saw.Excluded)
	}
	if saw.Selected != "hand" {
		t.Fatalf("the merge saw selection %q, want hand", saw.Selected)
	}
	if len(merged) != 3 {
		t.Fatalf("merged rows = %+v, want the stored rows plus found", merged)
	}
	list, err := s.Models()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Model{}
	for _, row := range list {
		got[row.Name] = row
	}
	if len(got) != 3 || got["gpt-4o"].Enabled || !got["hand"].Manual || !got["found"].Discovered {
		t.Fatalf("stored rows after the merge = %+v", list)
	}

	// A clear moves the revision, so a discovery that started before it is
	// refused and writes nothing.
	if _, err := s.ClearModels("p"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveDiscoveredCatalog("p", start, time.Now(), func(DiscoveredCatalog) []Model {
		t.Fatal("the merge ran after the result was fenced off")
		return nil
	}); !errors.Is(err, ErrCatalogSuperseded) {
		t.Fatalf("write after a clear = %v, want ErrCatalogSuperseded", err)
	}
	if list, err := s.Models(); err != nil || len(list) != 0 {
		t.Fatalf("a fenced discovery refilled the cleared catalog: %+v, %v", list, err)
	}

	// Discovery off refuses the write even when the revision matches.
	current, err := s.DiscoveryFence("p")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetProviderAutoModels("p", false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveDiscoveredCatalog("p", current.Revision, time.Now(), func(DiscoveredCatalog) []Model {
		t.Fatal("the merge ran with discovery off")
		return nil
	}); !errors.Is(err, ErrDiscoveryOff) {
		t.Fatalf("write with discovery off = %v, want ErrDiscoveryOff", err)
	}
}

// TestProviderModelSelectionsMigration preserves the old default and remembers
// selections independently after the active provider changes.
func TestProviderModelSelectionsMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v11.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(strings.Join(migrations[:11], "\n") + `
		INSERT INTO providers(id,name,kind,base_url,api_key,enabled) VALUES
			('codex','Codex','codex-cli','','',1), ('opencode','OpenCode','opencode-cli','','',1);
		INSERT INTO settings(key,value) VALUES ('default_model.provider','codex'), ('default_model.name','codex-model');
		PRAGMA user_version=11;`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if active, models, err := s.ModelSelections(); err != nil || active != "codex" || models["codex"] != "codex-model" {
		t.Fatalf("migrated selections = %q, %v, %v", active, models, err)
	}
	if err := s.SetDefaultModel("opencode", "default"); err != nil {
		t.Fatal(err)
	}
	if active, models, err := s.ModelSelections(); err != nil || active != "opencode" || models["opencode"] != "default" || models["codex"] != "codex-model" {
		t.Fatalf("selections after switching provider = %q, %v, %v", active, models, err)
	}
	if models, err := s.Models(); err != nil || len(models) != 2 || models[0].Name != "default" || models[1].Name != "default" {
		t.Fatalf("built-in CLI models = %v, %v", models, err)
	}
}

func TestInvalidatedCatalogPersistsUntilSuccessfulRefresh(t *testing.T) {
	s, path := openTemp(t)
	provider := Provider{ID: "p", Name: "Provider", Kind: KindOpenAI, Enabled: true}
	if err := s.SaveProvider(provider); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveModelCatalog(provider.ID, []Model{{Name: "cached", Enabled: true}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	provider.BaseURL = "https://new.example"
	if err := s.UpdateProviderConnection(provider); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err := reopened.Providers()
	if err != nil || len(got) != 1 || !got[0].ModelsInvalidated || !got[0].ModelsRefreshedAt.IsZero() {
		t.Fatalf("reopened invalidated provider = %v, %v", got, err)
	}
	if err := reopened.SaveModels(provider.ID, []Model{{Name: "cached", Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	got, err = reopened.Providers()
	if err != nil || !got[0].ModelsInvalidated {
		t.Fatalf("catalog replacement cleared invalidation: %v, %v", got, err)
	}
	if err := reopened.SaveModelCatalog(provider.ID, []Model{{Name: "new", Enabled: true}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	got, err = reopened.Providers()
	if err != nil || got[0].ModelsInvalidated || got[0].ModelsRefreshedAt.IsZero() {
		t.Fatalf("successful refresh did not clear invalidation: %v, %v", got, err)
	}
}

func TestCatalogReplacementPreservesLegacyMissingSelection(t *testing.T) {
	s, _ := openTemp(t)
	if err := s.SaveProvider(Provider{ID: "p", Name: "Provider", Kind: KindOpenAI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetProviderModel("p", "legacy"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveModels("p", []Model{{Name: "other", Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	_, selections, err := s.ModelSelections()
	if err != nil || selections["p"] != "legacy" {
		t.Fatalf("legacy selection = %v, %v", selections, err)
	}
}

func TestFileModes(t *testing.T) {
	s, path := openTemp(t)
	if runtime.GOOS == "windows" {
		t.Skip("unix permission bits")
	}
	if _, err := s.CreateConversation("x", ""); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v err %v", fi.Mode(), err)
	}
	di, _ := os.Stat(filepath.Dir(path))
	if di.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", di.Mode())
	}
}

func TestProvidersModelsSettings(t *testing.T) {
	s, _ := openTemp(t)
	p := Provider{ID: "p1", Name: "A", Kind: KindOpenAI, BaseURL: "https://x", HasKey: true, Enabled: true}
	if err := s.SaveProvider(p); err != nil {
		t.Fatal(err)
	}
	// Catalog discovery starts on for a new provider, so the record read
	// back carries auto_models even though the save was built from a zero
	// value; from here on the struct tracks what the row holds.
	p.AutoModels = true
	p.Name = "A2"
	p.Enabled = false
	p.ModelsURL = "https://models.example.com/v1"
	if err := s.SaveProvider(p); err != nil {
		t.Fatal(err)
	}
	got, err := s.Providers()
	if err != nil || len(got) != 1 || !sameProviderRecord(got[0], p) {
		t.Fatalf("%v %v", got, err)
	}
	if err := s.SaveProvider(Provider{ID: "bad", Kind: "nope"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("kind: %v", err)
	}
	if err := s.SaveModels("p1", []Model{{ProviderID: "p1", Name: "m1", Enabled: true}, {ProviderID: "p1", Name: "m2", Enabled: false}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetModelEnabled("p1", "m2", true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetModelEnabled("p1", "zz", true); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	ms, _ := s.Models()
	if len(ms) != 2 || !ms[1].Enabled {
		t.Fatalf("%v", ms)
	}
	if err := s.SaveModels("p1", []Model{{ProviderID: "p1", Name: "m3", Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	if ms, _ = s.Models(); len(ms) != 1 || ms[0].Name != "m3" {
		t.Fatalf("replace: %v", ms)
	}
	if err := s.SaveModels("ghost", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ghost: %v", err)
	}
	if _, _, ok, _ := s.DefaultModel(); ok {
		t.Fatal("default should be unset")
	}
	if err := s.SetDefaultModel("p1", "m3"); err != nil {
		t.Fatal(err)
	}
	if pid, n, ok, _ := s.DefaultModel(); !ok || pid != "p1" || n != "m3" {
		t.Fatal(pid, n, ok)
	}
	if _, ok, _ := s.Setting("k"); ok {
		t.Fatal("k set")
	}
	s.SetSetting("k", "v1")
	s.SetSetting("k", "v2")
	if v, ok, _ := s.Setting("k"); !ok || v != "v2" {
		t.Fatal(v)
	}
	// cascade
	if err := s.DeleteProvider("p1"); err != nil {
		t.Fatal(err)
	}
	if ms, _ = s.Models(); len(ms) != 0 {
		t.Fatalf("models survived provider delete: %v", ms)
	}
}

func TestProviderProxyRoundTrip(t *testing.T) {
	s, _ := openTemp(t)
	want := Provider{
		ID: "p1", Name: "Relay", Kind: KindOpenAI, BaseURL: "https://relay.example.com/v1",
		ProxyURL: "socks5://alice@127.0.0.1:1080", HasProxyPassword: true, Enabled: true,
	}
	if err := s.SaveProvider(want); err != nil {
		t.Fatal(err)
	}
	got, err := s.Providers()
	if err != nil || len(got) != 1 {
		t.Fatalf("%v %v", got, err)
	}
	if got[0].ProxyURL != want.ProxyURL || !got[0].HasProxyPassword {
		t.Fatalf("proxy = %q has password %t", got[0].ProxyURL, got[0].HasProxyPassword)
	}
	if got[0].ProxyPassword != "" {
		t.Fatal("the store must not hand out a proxy password")
	}
	if err := s.SaveProvider(Provider{ID: "orphan", Kind: KindOpenAI, HasProxyPassword: true}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("orphan proxy password: %v", err)
	}
	if err := s.SaveProvider(Provider{ID: "cli", Kind: KindCodexCLI, ProxyURL: "http://127.0.0.1:7890"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CLI proxy: %v", err)
	}
}

func TestProviderAuthStyleRoundTrip(t *testing.T) {
	s, _ := openTemp(t)
	want := Provider{ID: "p1", Name: "Relay", Kind: KindAnthropic, BaseURL: "https://relay.example.com", AuthStyle: AuthStyleBearer, HasKey: true, Enabled: true}
	if err := s.SaveProvider(want); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveProvider(Provider{ID: "p2", Name: "OpenAI", Kind: KindOpenAI, BaseURL: "https://api.example.com/v1", AuthStyle: AuthStyleBearer, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveProvider(Provider{ID: "bad", Kind: KindAnthropic, AuthStyle: "basic"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown style: %v", err)
	}
	got, err := s.Providers()
	if err != nil || len(got) != 2 {
		t.Fatalf("%v %v", got, err)
	}
	byID := map[string]Provider{}
	for _, provider := range got {
		byID[provider.ID] = provider
	}
	if byID["p1"].AuthStyle != AuthStyleBearer {
		t.Fatalf("Anthropic style = %q, want %q", byID["p1"].AuthStyle, AuthStyleBearer)
	}
	// An OpenAI-compatible provider has no header choice: bearer is inherent.
	if byID["p2"].AuthStyle != "" {
		t.Fatalf("OpenAI style = %q, want empty", byID["p2"].AuthStyle)
	}
}

func TestProviderAPIFormatRoundTrip(t *testing.T) {
	s, _ := openTemp(t)
	for _, provider := range []Provider{
		{ID: "responses", Name: "A", Kind: KindOpenAI, BaseURL: "https://gw.example.com/v1", APIFormat: APIFormatResponses, Enabled: true},
		{ID: "chat", Name: "B", Kind: KindOpenAI, APIFormat: APIFormatChat, Enabled: true},
		{ID: "claude", Name: "C", Kind: KindAnthropic, APIFormat: APIFormatResponses, Enabled: true},
	} {
		if err := s.SaveProvider(provider); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SaveProvider(Provider{ID: "bad", Kind: KindOpenAI, APIFormat: "completions"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown format: %v", err)
	}
	if err := s.SaveProvider(Provider{ID: "cli", Kind: KindCodexCLI, APIFormat: APIFormatResponses}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CLI provider with a format: %v", err)
	}
	got, err := s.Providers()
	if err != nil || len(got) != 3 {
		t.Fatalf("%v %v", got, err)
	}
	formats := map[string]string{}
	for _, provider := range got {
		formats[provider.ID] = provider.APIFormat
	}
	// Chat Completions is stored as the empty value and Anthropic has no format.
	if formats["responses"] != APIFormatResponses || formats["chat"] != "" || formats["claude"] != "" {
		t.Fatalf("formats = %v", formats)
	}
	// Switching back to Chat Completions overwrites the stored format.
	if err := s.SaveProvider(Provider{ID: "responses", Name: "A", Kind: KindOpenAI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.Providers(); got[0].ID != "responses" || got[0].APIFormat != "" {
		t.Fatalf("after switching back: %#v", got[0])
	}
}

// A database written before bearer authentication existed must migrate without
// losing providers, and every existing row keeps the historical x-api-key
// behavior.
func TestVersion2DatabaseMigratesWithTheDefaultAuthStyle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ai.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for index := 0; index < 2; index++ {
		if _, err := raw.Exec(migrations[index]); err != nil {
			t.Fatalf("create v%d: %v", index+1, err)
		}
	}
	if _, err := raw.Exec(`PRAGMA user_version = 2`); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO providers(id,name,kind,base_url,api_key,enabled,has_key) VALUES('old','Old','anthropic','https://old.example.com','',1,0)`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != schemaVersion {
		t.Fatalf("version = %d, err %v, want %d", version, err, schemaVersion)
	}
	got, err := s.Providers()
	if err != nil || len(got) != 1 {
		t.Fatalf("providers = %v, err %v", got, err)
	}
	if got[0].ID != "old" || got[0].AuthStyle != "" || got[0].APIFormat != "" || got[0].ProxyURL != "" || got[0].HasProxyPassword {
		t.Fatalf("migrated provider = %#v", got[0])
	}
}

func TestKeyRedaction(t *testing.T) {
	const key = "sk-very-secret"
	p := Provider{ID: "p", Kind: KindOpenAI, APIKey: key, ProxyPassword: "proxy-secret"}
	for _, out := range []string{
		fmt.Sprint(p), fmt.Sprintf("%v", p), fmt.Sprintf("%+v", p), fmt.Sprintf("%#v", p), fmt.Sprintf("%s", p),
		fmt.Sprintf("%v", &p), fmt.Sprintf("%v", []Provider{p}),
	} {
		if strings.Contains(out, key) || strings.Contains(out, "proxy-secret") {
			t.Fatalf("secret leaked: %s", out)
		}
	}
	s, _ := openTemp(t)
	// error paths with a key in the argument
	err := s.SaveProvider(Provider{ID: "", Kind: "bad", APIKey: key})
	if err == nil || strings.Contains(err.Error(), key) {
		t.Fatalf("error %v", err)
	}
	s.Close()
	err = s.SaveProvider(Provider{ID: "p", Kind: KindOpenAI, APIKey: key})
	if err == nil || strings.Contains(err.Error(), key) {
		t.Fatalf("closed error %v", err)
	}
}

func TestConversationSessionsRoundTrip(t *testing.T) {
	s, _ := openTemp(t)
	c, err := s.CreateConversation("topic", "host")
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Conversation(c.ID)
	if err != nil || got.Title != "topic" || got.SessionLabel != "host" || !got.Created.Equal(c.Created) {
		t.Fatalf("Conversation = %+v, %v", got, err)
	}
	if _, err := s.Conversation(999); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	for _, id := range []string{"ses_a", "ses_b", "ses_a"} {
		if err := s.AddConversationSession(c.ID, "p", "opencode-cli", id); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddConversationSession(c.ID, "p", "opencode-cli", ""); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	sessions, err := s.ConversationSessions(c.ID)
	if err != nil || len(sessions) != 2 || sessions[0].SessionID != "ses_a" || sessions[1].SessionID != "ses_b" ||
		sessions[0].ProviderID != "p" || sessions[0].ProviderKind != "opencode-cli" {
		t.Fatalf("ConversationSessions = %+v, %v", sessions, err)
	}
	if err := s.DeleteConversation(c.ID); err != nil {
		t.Fatal(err)
	}
	if sessions, err = s.ConversationSessions(c.ID); err != nil || len(sessions) != 0 {
		t.Fatalf("sessions survived conversation delete: %+v, %v", sessions, err)
	}
}

func TestConversationsRoundTrip(t *testing.T) {
	s, _ := openTemp(t)
	c1, _ := s.CreateConversation("first", "host-a")
	time.Sleep(time.Millisecond)
	c2, _ := s.CreateConversation("second", "")
	list, _ := s.Conversations("", 0)
	if len(list) != 2 || list[0].ID != c2.ID {
		t.Fatalf("order %v", list)
	}
	tj := []byte(`[{"id":"1","name":"run","args":{"a":"\u0000"}}]`)
	time.Sleep(time.Millisecond)
	m, err := s.AppendMessage(c1.ID, StoredMessage{Role: "assistant", Text: "héllo", Reasoning: "think", ToolJSON: tj})
	if err != nil || m.ID == 0 {
		t.Fatal(m, err)
	}
	s.AppendMessage(c1.ID, StoredMessage{Role: "user", Text: "second msg"})
	msgs, _ := s.Messages(c1.ID)
	if len(msgs) != 2 || msgs[0].Text != "héllo" || msgs[0].Reasoning != "think" ||
		!bytes.Equal(msgs[0].ToolJSON, tj) || msgs[1].ToolJSON != nil || !msgs[0].Created.Equal(m.Created) {
		t.Fatalf("%+v", msgs)
	}
	list, _ = s.Conversations("", 0)
	if list[0].ID != c1.ID || !list[0].Updated.After(c1.Updated) || list[0].SessionLabel != "host-a" {
		t.Fatalf("bump failed: %+v", list)
	}
	if err := s.RenameConversation(c1.ID, "renamed"); err != nil {
		t.Fatal(err)
	}
	if err := s.RenameConversation(999, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := s.AppendMessage(999, StoredMessage{Role: "user"}); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if list, _ = s.Conversations("", 1); len(list) != 1 {
		t.Fatal("limit")
	}
	if err := s.DeleteConversation(c1.ID); err != nil {
		t.Fatal(err)
	}
	if msgs, _ = s.Messages(c1.ID); len(msgs) != 0 {
		t.Fatal("messages survived")
	}
	s.AppendMessage(c2.ID, StoredMessage{Role: "user", Text: "x"})
	if err := s.DeleteAllConversations(); err != nil {
		t.Fatal(err)
	}
	if list, _ = s.Conversations("", 0); len(list) != 0 {
		t.Fatal("not cleared")
	}
	var n int
	s.db.QueryRow(`SELECT count(*) FROM messages`).Scan(&n)
	if n != 0 {
		t.Fatal("orphan messages")
	}
}

func TestBounds(t *testing.T) {
	s, _ := openTemp(t)
	if _, err := s.CreateConversation(strings.Repeat("a", MaxTitleBytes+1), ""); !errors.Is(err, ErrTooLarge) {
		t.Fatal(err)
	}
	c, _ := s.CreateConversation(strings.Repeat("a", MaxTitleBytes), "")
	_, err := s.AppendMessage(c.ID, StoredMessage{Role: "user", Text: strings.Repeat("a", MaxTextBytes+1)})
	var le *LimitError
	if !errors.As(err, &le) || !errors.Is(err, ErrTooLarge) {
		t.Fatal(err)
	}
	if _, err := s.AppendMessage(c.ID, StoredMessage{Role: "user", Text: strings.Repeat("a", MaxTextBytes)}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		s.CreateConversation("t", "")
	}
	if l, _ := s.Conversations("", 1_000_000); len(l) != 4 {
		t.Fatal(len(l))
	}
}

func TestSearchEscaping(t *testing.T) {
	s, _ := openTemp(t)
	mk := func(title, text string) int64 {
		c, _ := s.CreateConversation(title, "")
		if text != "" {
			s.AppendMessage(c.ID, StoredMessage{Role: "user", Text: text})
		}
		return c.ID
	}
	pct := mk("100% done", "")
	under := mk("plain", "snake_case word")
	back := mk("plain2", `path C:\temp`)
	other := mk("abc", "a1b and 100 plus")
	ci := mk("Hello", "")
	_ = other
	check := func(q string, want ...int64) {
		t.Helper()
		l, err := s.Conversations(q, 0)
		if err != nil || len(l) != len(want) {
			t.Fatalf("%q: %v %v", q, l, err)
		}
		got := map[int64]bool{}
		for _, c := range l {
			got[c.ID] = true
		}
		for _, w := range want {
			if !got[w] {
				t.Fatalf("%q missing %d", q, w)
			}
		}
	}
	check("100%", pct)
	check("e_c", under)
	check("a_b") // '_' must not be a wildcard (a1b present)
	check("%", pct)
	check(`\temp`, back)  // backslash literal
	check("hello", ci)    // case-insensitive
	check("SNAKE", under) // message text search
	check("zzz-no-match")
}

func TestConversationsUnicodeSearch(t *testing.T) {
	s, _ := openTemp(t)
	mk := func(title string, updated int64, texts ...string) int64 {
		c, err := s.CreateConversation(title, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range texts {
			if _, err := s.AppendMessage(c.ID, StoredMessage{Role: "user", Text: text}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.Executor().Exec(`UPDATE conversations SET updated=? WHERE id=?`, updated, c.ID); err != nil {
			t.Fatal(err)
		}
		return c.ID
	}

	// Older than 50 newer rows, matching in title, message, or both (deduplicated).
	inTitle := mk("Проверка ASCII Ё", 10)
	inMessage := mk("older body", 20, "note: Проверка ASCII Ё", "second Проверка Ё match")
	inBoth := mk("Проверка ASCII Ё tie-low", 30, "Проверка ASCII Ё body")
	tieHigh := mk("Проверка ASCII Ё tie-high", 30)
	literal := mk(`100%_done \path`, 40, `body 100%_done \path`)
	nonLiteral := mk("100abdone path", 45, "100abdone path")
	_ = nonLiteral

	for i := 0; i < 55; i++ {
		mk(fmt.Sprintf("recent-%02d", i), int64(100+i), "unrelated newer message")
	}

	checkOrder := func(q string, limit int, want ...int64) {
		t.Helper()
		got, err := s.Conversations(q, limit)
		if err != nil {
			t.Fatalf("%q (limit %d): %v", q, limit, err)
		}
		if len(got) != len(want) {
			ids := make([]int64, len(got))
			for i, c := range got {
				ids[i] = c.ID
			}
			t.Fatalf("%q (limit %d): got %v, want %v", q, limit, ids, want)
		}
		for i, id := range want {
			if got[i].ID != id {
				t.Fatalf("%q (limit %d): pos %d got %d, want %d", q, limit, i, got[i].ID, id)
			}
		}
	}

	// Case-insensitive Cyrillic, Yo, and ASCII across older-than-50 title and body,
	// deduplicated and ordered by updated DESC, id DESC.
	for _, q := range []string{"Проверка", "проверка", "Ё", "ё", "ASCII", "ascii"} {
		checkOrder(q, 50, tieHigh, inBoth, inMessage, inTitle)
	}
	// Limit applies after filtering.
	checkOrder("проверка", 2, tieHigh, inBoth)
	// Literal SQL LIKE wildcards and backslash stay literal.
	for _, q := range []string{"100%", "%_d", `\path`} {
		checkOrder(q, 50, literal)
	}
	// Cancelled context fails promptly.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.ConversationsContext(ctx, "проверка", 50); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled search: got %v, want context.Canceled", err)
	}
}

func TestReopenPersists(t *testing.T) {
	s, path := openTemp(t)
	s.SaveProvider(Provider{ID: "p", Kind: KindAnthropic, HasKey: true, Enabled: true})
	c, _ := s.CreateConversation("t", "l")
	s.AppendMessage(c.ID, StoredMessage{Role: "user", Text: "hi"})
	s.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if p, _ := s2.Providers(); len(p) != 1 || !p[0].HasKey {
		t.Fatal(p)
	}
	if m, _ := s2.Messages(c.ID); len(m) != 1 || m[0].Text != "hi" {
		t.Fatal(m)
	}
	var v int
	s2.db.QueryRow(`PRAGMA user_version`).Scan(&v)
	if v != schemaVersion {
		t.Fatal(v)
	}
}

func TestMigrateFromVersionZero(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v0.db")
	// A valid, empty sqlite database at version 0.
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 0; CREATE TABLE t(x); DROP TABLE t;`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.CreateConversation("ok", ""); err != nil {
		t.Fatal(err)
	}
	// Also a brand-new zero-byte file.
	p2 := filepath.Join(t.TempDir(), "empty.db")
	os.WriteFile(p2, nil, 0o600)
	s3, err := Open(p2)
	if err != nil {
		t.Fatal(err)
	}
	s3.Close()
}

func TestTooNewUntouched(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.db")
	db, _ := sql.Open("sqlite", path)
	if _, err := db.Exec(fmt.Sprintf(`CREATE TABLE t(x); PRAGMA user_version = %d`, schemaVersion+5)); err != nil {
		t.Fatal(err)
	}
	db.Close()
	before, _ := os.ReadFile(path)
	if _, err := Open(path); !errors.Is(err, ErrTooNew) {
		t.Fatalf("got %v", err)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("file modified")
	}
	if _, err := os.Stat(path + "-journal"); err == nil {
		t.Fatal("journal left behind")
	}
}

func TestCorruptUntouched(t *testing.T) {
	dir := t.TempDir()
	cases := map[string][]byte{
		"garbage":   bytes.Repeat([]byte("not a database "), 100),
		"short":     []byte("hello"),
		"truncated": append([]byte("SQLite format 3\x00"), make([]byte, 30)...),
	}
	for name, data := range cases {
		path := filepath.Join(dir, name)
		os.WriteFile(path, data, 0o600)
		if _, err := Open(path); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("%s: %v", name, err)
		}
		after, _ := os.ReadFile(path)
		if !bytes.Equal(data, after) {
			t.Fatalf("%s modified", name)
		}
	}
}

func TestConcurrent(t *testing.T) {
	s, _ := openTemp(t)
	c, _ := s.CreateConversation("c", "")
	var wg sync.WaitGroup
	errc := make(chan error, 64)
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				if _, err := s.AppendMessage(c.ID, StoredMessage{Role: "user", Text: fmt.Sprintf("w%d-%d", w, i)}); err != nil {
					errc <- err
					return
				}
			}
		}(w)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				if _, err := s.Conversations("w1", 10); err != nil {
					errc <- err
					return
				}
				if _, err := s.Messages(c.ID); err != nil {
					errc <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errc)
	for err := range errc {
		t.Fatal(err)
	}
	if m, _ := s.Messages(c.ID); len(m) != 100 {
		t.Fatal(len(m))
	}
}

func benchStore(b *testing.B) (*Store, int64) {
	s, _ := openTemp(b)
	var first int64
	for i := 0; i < 200; i++ {
		c, _ := s.CreateConversation(fmt.Sprintf("conversation %d", i), "")
		if i == 0 {
			first = c.ID
		}
		for j := 0; j < 10; j++ {
			s.AppendMessage(c.ID, StoredMessage{Role: "user", Text: fmt.Sprintf("message %d of %d: lorem ipsum dolor sit amet", j, i)})
		}
	}
	return s, first
}

func BenchmarkAppendMessage(b *testing.B) {
	s, id := benchStore(b)
	m := StoredMessage{Role: "assistant", Text: strings.Repeat("x", 512)}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.AppendMessage(id, m); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkConversationsSearch(b *testing.B) {
	s, _ := benchStore(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.Conversations("of 199", 50); err != nil {
			b.Fatal(err)
		}
	}
}

// A provider's key is never written to the file by SaveProvider, only the fact
// that one exists.
func TestSaveProviderNeverWritesKey(t *testing.T) {
	const key = "sk-plaintext-must-not-land-on-disk"
	s, path := openTemp(t)
	if err := s.SaveProvider(Provider{ID: "p", Kind: KindOpenAI, APIKey: key, HasKey: true}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Providers()
	if err != nil || len(got) != 1 || !got[0].HasKey || got[0].APIKey != "" {
		t.Fatalf("%v %v", got, err)
	}
	if legacy, err := s.LegacyKeys(); err != nil || len(legacy) != 0 {
		t.Fatalf("legacy %v %v", legacy, err)
	}
	s.Close()
	raw, err := os.ReadFile(path)
	if err != nil || bytes.Contains(raw, []byte(key)) {
		t.Fatalf("key reached the database file (read err %v)", err)
	}
}

// A schema v1 database keeps its providers, learns which of them had a key, and
// hands the plaintext keys out exactly once.
func TestMigrateV1ProvidersToV2(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ai.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(migrations[0] + `;
		INSERT INTO providers VALUES('a','A','openai','https://x','sk-old',1);
		INSERT INTO providers VALUES('b','B','anthropic','','',0);
		INSERT INTO models VALUES('a','m',1);
		PRAGMA user_version = 1`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.Providers()
	if err != nil || len(got) != 2 {
		t.Fatalf("%v %v", got, err)
	}
	if got[0].ID != "a" || !got[0].HasKey || !got[0].Enabled || got[1].ID != "b" || got[1].HasKey {
		t.Fatalf("providers after migration: %v", got)
	}
	if ms, _ := s.Models(); len(ms) != 1 {
		t.Fatalf("models lost: %v", ms)
	}
	legacy, err := s.LegacyKeys()
	if err != nil || len(legacy) != 1 || legacy["a"] != "sk-old" {
		t.Fatalf("legacy %v %v", legacy, err)
	}
	if err := s.ClearLegacyKey("a"); err != nil {
		t.Fatal(err)
	}
	if legacy, _ := s.LegacyKeys(); len(legacy) != 0 {
		t.Fatalf("legacy key survived clear: %v", legacy)
	}
	if got, _ := s.Providers(); !got[0].HasKey {
		t.Fatal("clearing the legacy key must not clear has_key")
	}
}

func TestAuditKeepsASummaryNewestFirstAndPrunesByAge(t *testing.T) {
	s, _ := openTemp(t)
	now := time.Now()
	old := AuditEntry{At: now.Add(-48 * time.Hour), HostID: "h1", HostLabel: "web", Tool: "terminal_exec", Summary: "uptime", Outcome: AuditOK}
	recent := AuditEntry{At: now, HostID: "h2", HostLabel: "db", Tool: "sftp_read", Summary: "/etc/passwd", Outcome: AuditRefused}
	for _, entry := range []AuditEntry{old, recent} {
		if err := s.RecordAudit(entry); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := s.Audit(10)
	if err != nil || len(entries) != 2 || entries[0].HostLabel != "db" || entries[1].Summary != "uptime" {
		t.Fatalf("entries = %+v, err %v", entries, err)
	}
	if got, err := s.PruneAudit(now.Add(-24 * time.Hour)); err != nil || got != 1 {
		t.Fatalf("pruned %d, %v", got, err)
	}
	if entries, _ := s.Audit(10); len(entries) != 1 || entries[0].Outcome != AuditRefused {
		t.Fatalf("after prune: %+v", entries)
	}
	if err := s.ClearAudit(); err != nil {
		t.Fatal(err)
	}
	if entries, _ := s.Audit(10); len(entries) != 0 {
		t.Fatalf("after clear: %+v", entries)
	}
}

func TestAuditCutsALongSummaryOnACharacterBoundaryAndNeedsAToolAndOutcome(t *testing.T) {
	s, _ := openTemp(t)
	long := strings.Repeat("命", MaxAuditSummaryBytes) // 3 bytes each
	if err := s.RecordAudit(AuditEntry{Tool: "terminal_exec", Summary: long, Outcome: AuditOK}); err != nil {
		t.Fatal(err)
	}
	entries, _ := s.Audit(1)
	if len(entries) != 1 || len(entries[0].Summary) > MaxAuditSummaryBytes || !utf8.ValidString(entries[0].Summary) {
		t.Fatalf("summary length %d valid %v", len(entries[0].Summary), utf8.ValidString(entries[0].Summary))
	}
	if err := s.RecordAudit(AuditEntry{Outcome: AuditOK}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("no tool: %v", err)
	}
	if err := s.RecordAudit(AuditEntry{Tool: "x"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("no outcome: %v", err)
	}
}

func TestModelReasoningPersistenceAndRetention(t *testing.T) {
	s, _ := openTemp(t)
	p := Provider{ID: "p1", Name: "Provider", Kind: "openai", BaseURL: "https://api.openai.com", Enabled: true}
	if err := s.SaveProvider(p); err != nil {
		t.Fatal(err)
	}

	modelWithReasoning := Model{
		ProviderID: "p1",
		Name:       "o3-mini",
		Enabled:    true,
		Reasoning: &ReasoningConfig{
			Levels:  []string{"low", "medium", "high"},
			Default: "medium",
		},
	}
	modelPlain := Model{
		ProviderID: "p1",
		Name:       "gpt-4o",
		Enabled:    true,
	}

	if err := s.SaveModels("p1", []Model{modelWithReasoning, modelPlain}); err != nil {
		t.Fatal(err)
	}

	models, err := s.Models()
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 {
		t.Fatalf("expected 2 models, got %d", len(models))
	}

	var foundO3, found4o *Model
	for i := range models {
		if models[i].Name == "o3-mini" {
			foundO3 = &models[i]
		} else if models[i].Name == "gpt-4o" {
			found4o = &models[i]
		}
	}

	if foundO3 == nil || foundO3.Reasoning == nil {
		t.Fatalf("expected o3-mini to have reasoning config, got %+v", foundO3)
	}
	if !slices.Equal(foundO3.Reasoning.Levels, []string{"low", "medium", "high"}) || foundO3.Reasoning.Default != "medium" {
		t.Fatalf("unexpected o3 reasoning: %+v", foundO3.Reasoning)
	}
	if found4o == nil || found4o.Reasoning != nil {
		t.Fatalf("expected gpt-4o to have nil reasoning, got %+v", found4o)
	}

	// Test SetModelReasoning
	updatedCfg := &ReasoningConfig{
		Levels:  []string{"low", "high"},
		Default: "high",
	}
	if err := s.SetModelReasoning("p1", "o3-mini", updatedCfg, "", false); err != nil {
		t.Fatal(err)
	}
	models, _ = s.Models()
	for _, m := range models {
		if m.Name == "o3-mini" {
			if !slices.Equal(m.Reasoning.Levels, []string{"low", "high"}) || m.Reasoning.Default != "high" {
				t.Fatalf("updated reasoning mismatch: %+v", m.Reasoning)
			}
		}
	}

	// Test SetModelReasoning disabled
	if err := s.SetModelReasoning("p1", "o3-mini", nil, "", true); err != nil {
		t.Fatal(err)
	}
	models, _ = s.Models()
	for _, m := range models {
		if m.Name == "o3-mini" {
			if !m.ReasoningDisabled || m.Reasoning != nil {
				t.Fatalf("expected o3-mini to be ReasoningDisabled, got %+v", m)
			}
		}
	}

	// Re-enable with custom config
	_ = s.SetModelReasoning("p1", "o3-mini", updatedCfg, "", false)

	// Test retention: SaveModels without reasoning config should keep existing reasoning config
	if err := s.SaveModels("p1", []Model{{ProviderID: "p1", Name: "o3-mini", Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	models, _ = s.Models()
	if len(models) != 1 || models[0].Reasoning == nil || models[0].Reasoning.Default != "high" {
		t.Fatalf("expected retained reasoning after SaveModels, got %+v", models)
	}
}

func TestAuditForHostsMatchesWholeIDsNewestFirst(t *testing.T) {
	s, _ := openTemp(t)
	now := time.Now()
	for index, entry := range []AuditEntry{
		{HostID: "host_a", Tool: "terminal_exec", Summary: "one"},
		{HostID: "hostXa", Tool: "terminal_exec", Summary: "looks like host_a to a wildcard"},
		{HostID: "host_b,host_a", Tool: "terminal_exec_many", Summary: "two"},
		{HostID: "host_ab", Tool: "terminal_exec", Summary: "a longer id that contains host_a"},
		{Tool: "note_query", HostLabel: "notes", Summary: "list"},
	} {
		entry.At, entry.Outcome = now.Add(time.Duration(index)*time.Second), AuditOK
		if err := s.RecordAudit(entry); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := s.AuditForHosts([]string{"host_a"}, 10)
	if err != nil || len(entries) != 2 || entries[0].Summary != "two" || entries[1].Summary != "one" {
		t.Fatalf("host_a entries = %+v, %v", entries, err)
	}
	if entries, _ := s.AuditForHosts([]string{"host_a"}, 1); len(entries) != 1 || entries[0].Summary != "two" {
		t.Fatalf("limit not applied: %+v", entries)
	}
	if entries, _ := s.AuditForHosts([]string{"host_b", "host_ab"}, 10); len(entries) != 2 {
		t.Fatalf("several hosts = %+v", entries)
	}
	if entries, err := s.AuditForHosts(nil, 10); err != nil || len(entries) != 0 {
		t.Fatalf("no hosts must mean no entries: %+v, %v", entries, err)
	}
}

func TestModelAutoReasoningDefaultOverride(t *testing.T) {
	s, _ := openTemp(t)
	p := Provider{ID: "p1", Name: "Provider", Kind: "openai", BaseURL: "https://api.openai.com", Enabled: true}
	if err := s.SaveProvider(p); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveModels("p1", []Model{{ProviderID: "p1", Name: "o3-mini", Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetModelReasoning("p1", "o3-mini", nil, "high", false); err != nil {
		t.Fatal(err)
	}
	models, err := s.Models()
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].Reasoning != nil || models[0].ReasoningDefaultOverride != "high" {
		t.Fatalf("auto default override not stored: %+v", models)
	}
	// A catalog refresh without reasoning fields keeps the auto default override.
	if err := s.SaveModels("p1", []Model{{ProviderID: "p1", Name: "o3-mini", Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	models, _ = s.Models()
	if len(models) != 1 || models[0].ReasoningDefaultOverride != "high" {
		t.Fatalf("auto default override lost on refresh: %+v", models)
	}
	// A manual configuration carries its own default and clears the auto one.
	cfg := &ReasoningConfig{Levels: []string{"low", "high"}, Default: "low"}
	if err := s.SetModelReasoning("p1", "o3-mini", cfg, "", false); err != nil {
		t.Fatal(err)
	}
	models, _ = s.Models()
	if len(models) != 1 || models[0].Reasoning == nil || models[0].Reasoning.Default != "low" || models[0].ReasoningDefaultOverride != "" {
		t.Fatalf("manual reasoning did not clear auto default: %+v", models)
	}
}

// sameProviderRecord compares two provider records; the Headers slice keeps
// Provider from comparing with ==.
func sameProviderRecord(a, b Provider) bool {
	aH, bH := a.Headers, b.Headers
	a.Headers, b.Headers = nil, nil
	same := a.ID == b.ID && a.Name == b.Name && a.Kind == b.Kind && a.BaseURL == b.BaseURL &&
		a.ModelsURL == b.ModelsURL && a.ProxyURL == b.ProxyURL && a.CLIPath == b.CLIPath &&
		a.AuthStyle == b.AuthStyle && a.APIFormat == b.APIFormat &&
		a.HasKey == b.HasKey && a.HasProxyPassword == b.HasProxyPassword && a.Enabled == b.Enabled &&
		a.ModelsRefreshedAt.Equal(b.ModelsRefreshedAt) && a.ModelsInvalidated == b.ModelsInvalidated
	if !same {
		return false
	}
	return slices.Equal(aH, bH)
}
