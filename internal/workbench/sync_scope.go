package workbench

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"motty/internal/configstore"
	"motty/internal/vault"
)

// A syncCategory is one kind of content cloud sync exchanges. The values are
// written to this device's own state, so they are stable words rather than
// numbers: reordering the settings page must not change what a saved exclusion
// means.
type syncCategory string

const (
	syncCategoryHosts         syncCategory = "hosts"
	syncCategorySettings      syncCategory = "settings"
	syncCategoryOutboundProxy syncCategory = "outbound-proxy"
	syncCategoryNotes         syncCategory = "notes"
	syncCategorySnippets      syncCategory = "snippets"
	syncCategoryRoutes        syncCategory = "routes"
	syncCategoryForwards      syncCategory = "forwards"
	syncCategoryWorkspaces    syncCategory = "workspaces"
	syncCategoryCredentials   syncCategory = "credentials"
	syncCategoryKeys          syncCategory = "keys"
	syncCategoryAI            syncCategory = "ai"
	syncCategoryRules         syncCategory = "rules"
	syncCategoryKnownHosts    syncCategory = "known-hosts"
)

// syncCategories is the selection in the order the settings page offers it.
var syncCategories = [...]syncCategory{
	syncCategoryHosts,
	syncCategorySettings,
	syncCategoryOutboundProxy,
	syncCategoryNotes,
	syncCategorySnippets,
	syncCategoryRoutes,
	syncCategoryForwards,
	syncCategoryWorkspaces,
	syncCategoryCredentials,
	syncCategoryKeys,
	syncCategoryAI,
	syncCategoryRules,
	syncCategoryKnownHosts,
}

// recordSyncCategory names the category a shared record belongs to. A kind this
// build does not know is not named: such a record is always exchanged, because
// only a build that knows it can decide that it is turned off.
func recordSyncCategory(kind string) (syncCategory, bool) {
	switch kind {
	case "host", "group":
		return syncCategoryHosts, true
	case kindSetting:
		return syncCategorySettings, true
	case "outbound-proxy":
		return syncCategoryOutboundProxy, true
	case "note", "note-folder":
		return syncCategoryNotes, true
	case kindSnippet, kindSnippetGroup:
		return syncCategorySnippets, true
	case "forward":
		return syncCategoryForwards, true
	case "proxy":
		return syncCategoryRoutes, true
	case kindWorkspaceTemplate:
		return syncCategoryWorkspaces, true
	case "credential":
		return syncCategoryCredentials, true
	case "proxy-profile":
		return syncCategorySettings, true
	case kindAIProvider, kindAICLIProvider:
		return syncCategoryAI, true
	case "bookmark", "highlight", "autofill", "trigger":
		return syncCategoryRules, true
	}
	return "", false
}

// secretSyncCategory names the category of a saved password. A name this build
// does not know is not named, so it stays out of the selection, like an unknown
// record kind. The logins of the sync service itself never reach here; they are
// excluded before any category is looked at.
func secretSyncCategory(name string) (syncCategory, bool) {
	switch {
	case strings.HasPrefix(name, "host:"), strings.HasPrefix(name, "host-proxy:"), strings.HasPrefix(name, "quick-connect:"):
		return syncCategoryHosts, true
	case name == proxyPasswordSecret:
		return syncCategoryOutboundProxy, true
	case strings.HasPrefix(name, "credential:"):
		return syncCategoryCredentials, true
	case strings.HasPrefix(name, "proxy-profile:"):
		return syncCategorySettings, true
	case strings.HasPrefix(name, "sshkey:"), strings.HasPrefix(name, "passphrase:"):
		return syncCategoryKeys, true
	case strings.HasPrefix(name, "aikey:"):
		return syncCategoryAI, true
	case strings.HasPrefix(name, "autofill:"), strings.HasPrefix(name, "trigger:"):
		return syncCategoryRules, true
	}
	return "", false
}

// syncScope is this installation's choice of what cloud sync exchanges. It is
// an installation setting, not part of the synchronized configuration: closing
// a category here changes nothing on the other computers. The zero value
// allows everything.
type syncScope struct {
	excluded []syncCategory // sorted; unknown words kept as they came
}

// syncScopeGeneration tracks one-time migrations of saved sync_excluded lists
// when a previously bundled category is split out on its own.
const syncScopeGeneration = 1

// migrateSyncScope preserves prior exclusions when upgrading from a build
// before a category was split out. Devices that previously excluded Settings
// also excluded the global outbound proxy; carry that exclusion over once so
// upgrading never starts syncing the global proxy or waking an all-off scope.
func migrateSyncScope(scope syncScope, generation int) syncScope {
	if generation < 1 && !scope.allows(syncCategorySettings) && scope.allows(syncCategoryOutboundProxy) {
		scope = scope.toggled(syncCategoryOutboundProxy)
	}
	return scope
}

// newSyncScope builds a scope from saved exclusions. Unknown words are kept so
// that a choice made by a newer build survives a save here.
func newSyncScope(excluded []syncCategory) syncScope {
	kept := make([]syncCategory, 0, len(excluded))
	for _, category := range excluded {
		if category != "" {
			kept = append(kept, category)
		}
	}
	slices.Sort(kept)
	return syncScope{excluded: slices.Compact(kept)}
}

// allows says whether a category is exchanged. The empty category stands for
// something this build has no category for, and is always allowed.
func (scope syncScope) allows(category syncCategory) bool {
	return category == "" || !slices.Contains(scope.excluded, category)
}

// allowsRecord says whether a record of this kind is exchanged. Installation
// records (the sync account and its category selection) stay with the
// installation: neither cloud sync nor a backup carries them to another one.
func (scope syncScope) allowsRecord(kind string) bool {
	if kind == kindDeviceSetting {
		return false
	}
	category, known := recordSyncCategory(kind)
	return !known || scope.allows(category)
}

// withoutDeviceRecords drops installation records from a set that is about to
// be exchanged with another machine.
func withoutDeviceRecords(records []configstore.Record) []configstore.Record {
	kept := make([]configstore.Record, 0, len(records))
	for _, record := range records {
		if record.Kind != kindDeviceSetting {
			kept = append(kept, record)
		}
	}
	return kept
}

// allowsSecret says whether a saved password is exchanged.
func (scope syncScope) allowsSecret(name string) bool {
	category, known := secretSyncCategory(name)
	return !known || scope.allows(category)
}

// allowsKnownHosts says whether the trusted host keys are exchanged.
func (scope syncScope) allowsKnownHosts() bool {
	return scope.allows(syncCategoryKnownHosts)
}

// empty reports that every category is off: there is nothing to sync, and the
// engine must not contact the service at all.
func (scope syncScope) empty() bool {
	for _, category := range syncCategories {
		if scope.allows(category) {
			return false
		}
	}
	return true
}

// toggled returns the scope with one category changed.
func (scope syncScope) toggled(category syncCategory) syncScope {
	next := append([]syncCategory(nil), scope.excluded...)
	if index := slices.Index(next, category); index >= 0 {
		next = slices.Delete(next, index, index+1)
	} else {
		next = append(next, category)
	}
	return newSyncScope(next)
}

// excludedCopy is what this scope saves: the closed categories, in a stable
// order, or nil when everything is open.
func (scope syncScope) excludedCopy() []syncCategory {
	if len(scope.excluded) == 0 {
		return nil
	}
	return append([]syncCategory(nil), scope.excluded...)
}

// filterRecords keeps the records a scope exchanges. Installation records and
// records of a closed category are dropped.
func (scope syncScope) filterRecords(records []configstore.Record) []configstore.Record {
	kept := make([]configstore.Record, 0, len(records))
	for _, record := range records {
		if record.Kind == kindDeviceSetting {
			continue
		}
		if len(scope.excluded) == 0 || scope.allowsRecord(record.Kind) {
			kept = append(kept, record)
		}
	}
	return kept
}

// filterSecrets keeps the saved passwords a scope exchanges.
func (scope syncScope) filterSecrets(secrets []vault.Secret) []vault.Secret {
	if len(scope.excluded) == 0 {
		return secrets
	}
	kept := make([]vault.Secret, 0, len(secrets))
	for _, secret := range secrets {
		if scope.allowsSecret(secret.Name) {
			kept = append(kept, secret)
		}
	}
	return kept
}

// restoreSyncScope applies the device-local sync category selection and its
// migration generation without disturbing the active cloud sync target.
func (state *State) restoreSyncScope(saved savedState) {
	state.syncScopeGen = saved.SyncScopeGeneration
	scope := newSyncScope(saved.SyncExcluded)
	opaqueGen := false
	if state.persisted.base != nil {
		_, opaqueGen = state.persisted.base.opaque[syncScopeGenerationKey]
	}
	if !opaqueGen {
		scope = migrateSyncScope(scope, saved.SyncScopeGeneration)
	}
	state.syncScope = scope
}

// restoreDeviceSettings applies installation records kept alongside shared
// records in the configuration store (sync account, category selection, and
// backup version retention).
func (state *State) restoreDeviceSettings(saved savedState) {
	state.restoreSync(saved.Sync)
	state.restoreSyncScope(saved)
	state.syncKeepVersions = saved.SyncKeepVersions
}

var (
	syncExcludedKey        = configstore.Key{Kind: kindDeviceSetting, ID: "sync_excluded"}
	syncScopeGenerationKey = configstore.Key{Kind: kindDeviceSetting, ID: "sync_scope_generation"}
)

// parseSyncExcludedData decodes the JSON array inside device-setting/sync_excluded.
// Every element must be a non-empty JSON string so null or malformed elements
// cannot silently turn a damaged or future-schema record into "sync everything".
func parseSyncExcludedData(data json.RawMessage) ([]syncCategory, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, errors.New("missing sync_excluded data")
	}
	var rawItems []json.RawMessage
	if err := json.Unmarshal(trimmed, &rawItems); err != nil {
		return nil, err
	}
	excluded := make([]syncCategory, 0, len(rawItems))
	for _, rawItem := range rawItems {
		itemTrimmed := bytes.TrimSpace(rawItem)
		if len(itemTrimmed) == 0 || itemTrimmed[0] != '"' {
			return nil, errors.New("invalid sync_excluded element")
		}
		var category syncCategory
		if err := json.Unmarshal(itemTrimmed, &category); err != nil {
			return nil, err
		}
		if category == "" {
			return nil, errors.New("empty sync_excluded element")
		}
		excluded = append(excluded, category)
	}
	return newSyncScope(excluded).excludedCopy(), nil
}

// decodeSyncAccountPayload reads the sync service record from
// device-setting/sync. An absent record represents an unconfigured account.
func decodeSyncAccountPayload(payload []byte, present bool) (*savedSync, error) {
	if !present {
		return nil, nil
	}
	if len(payload) == 0 {
		return nil, errors.New("empty sync payload")
	}
	var envelope recordPayload
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(envelope.Data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, errors.New("missing sync data")
	}
	var saved savedSync
	if err := json.Unmarshal(trimmed, &saved); err != nil {
		return nil, err
	}
	return &saved, nil
}

// decodeSyncExcludedPayload reads the excluded categories from a
// device-setting/sync_excluded record payload. Only an absent record
// (present == false) represents no exclusions; a present record with missing,
// null, or non-string-array data is treated as malformed so sync never silently
// opens every category.
func decodeSyncExcludedPayload(payload []byte, present bool) ([]syncCategory, error) {
	if !present {
		return nil, nil
	}
	if len(payload) == 0 {
		return nil, errors.New("empty sync_excluded payload")
	}
	var envelope recordPayload
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return nil, err
	}
	return parseSyncExcludedData(envelope.Data)
}

// decodeSyncScopeGenerationPayload reads the sync-scope migration generation
// from a device-setting/sync_scope_generation record payload. Only an absent
// record (present == false) represents generation 0 (pre-split); a present
// record with missing, null, or non-integer data is treated as malformed.
func decodeSyncScopeGenerationPayload(payload []byte, present bool) (int, error) {
	if !present {
		return 0, nil
	}
	if len(payload) == 0 {
		return 0, errors.New("empty sync_scope_generation payload")
	}
	var envelope recordPayload
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return 0, err
	}
	trimmed := bytes.TrimSpace(envelope.Data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, errors.New("missing sync_scope_generation data")
	}
	var generation int
	if err := json.Unmarshal(trimmed, &generation); err != nil {
		return 0, err
	}
	return generation, nil
}

// syncScopeOpaque reports whether the store base holds an unreadable
// sync_excluded or sync_scope_generation record.
func (state *State) syncScopeOpaque() bool {
	if state.persisted.base == nil {
		return false
	}
	_, opaqueExcluded := state.persisted.base.opaque[syncExcludedKey]
	_, opaqueGen := state.persisted.base.opaque[syncScopeGenerationKey]
	return opaqueExcluded || opaqueGen
}

func (state *State) applyRefreshedSyncAccount(base *configBase, entries []configstore.Entry) error {
	var syncPayload []byte
	var hasSync bool
	for _, entry := range entries {
		if entry.Kind == syncConfigKey.Kind && entry.ID == syncConfigKey.ID {
			syncPayload, hasSync = entry.Payload, true
			break
		}
	}
	baseSync, hadSync := base.payloads[syncConfigKey]
	_, hadOpaqueSync := base.opaque[syncConfigKey]
	if !hadOpaqueSync && hasSync == hadSync && bytes.Equal(syncPayload, baseSync) {
		return nil
	}
	savedSyncVal, err := decodeSyncAccountPayload(syncPayload, hasSync)
	if err != nil {
		return err
	}
	state.restoreSync(savedSyncVal)
	if hasSync {
		base.payloads[syncConfigKey] = append([]byte(nil), syncPayload...)
	} else {
		delete(base.payloads, syncConfigKey)
	}
	delete(base.opaque, syncConfigKey)
	if state.hasSaved() {
		state.lastSaved().Sync = savedSyncVal
	}
	return nil
}

// refreshSyncAccountFromStore picks up sync account changes written to the
// shared store by another session without failing on an unrelated unreadable
// sync_excluded record. Used after a completed upload so persisting the new
// progress or created Gist ID is never blocked by scope-record errors.
func (state *State) refreshSyncAccountFromStore() error {
	if !state.hasStore() {
		return nil
	}
	base := state.base()
	entries, _, err := state.store().Load()
	if err != nil {
		return err
	}
	return state.applyRefreshedSyncAccount(base, entries)
}

// refreshSyncScopeFromStore picks up sync account, sync_excluded, or
// sync_scope_generation changes written to the shared store by another session
// (such as another browser tab connected to the same relay) since this window
// last read or wrote them. Unsaved in-memory edits stay untouched when the
// store still matches base.
func (state *State) refreshSyncScopeFromStore() error {
	if !state.hasStore() {
		return nil
	}
	base := state.base()
	entries, _, err := state.store().Load()
	if err != nil {
		return err
	}
	if err := state.applyRefreshedSyncAccount(base, entries); err != nil {
		return err
	}
	var excludedPayload, genPayload []byte
	var hasExcluded, hasGen bool
	for _, entry := range entries {
		switch (configstore.Key{Kind: entry.Kind, ID: entry.ID}) {
		case syncExcludedKey:
			excludedPayload, hasExcluded = entry.Payload, true
		case syncScopeGenerationKey:
			genPayload, hasGen = entry.Payload, true
		}
	}
	baseExcluded, hadExcluded := base.payloads[syncExcludedKey]
	baseGen, hadGen := base.payloads[syncScopeGenerationKey]
	_, hadOpaqueExcluded := base.opaque[syncExcludedKey]
	_, hadOpaqueGen := base.opaque[syncScopeGenerationKey]
	if !hadOpaqueExcluded && !hadOpaqueGen &&
		hasExcluded == hadExcluded && bytes.Equal(excludedPayload, baseExcluded) &&
		hasGen == hadGen && bytes.Equal(genPayload, baseGen) {
		return nil
	}
	excluded, err := decodeSyncExcludedPayload(excludedPayload, hasExcluded)
	if err != nil {
		return err
	}
	generation, err := decodeSyncScopeGenerationPayload(genPayload, hasGen)
	if err != nil {
		return err
	}
	rawScope := newSyncScope(excluded)
	state.syncScopeGen = generation
	state.syncScope = migrateSyncScope(rawScope, generation)
	if hasExcluded {
		base.payloads[syncExcludedKey] = append([]byte(nil), excludedPayload...)
	} else {
		delete(base.payloads, syncExcludedKey)
	}
	delete(base.opaque, syncExcludedKey)
	if hasGen {
		base.payloads[syncScopeGenerationKey] = append([]byte(nil), genPayload...)
	} else {
		delete(base.payloads, syncScopeGenerationKey)
	}
	delete(base.opaque, syncScopeGenerationKey)
	if state.hasSaved() {
		last := state.lastSaved()
		last.SyncExcluded = rawScope.excludedCopy()
		last.SyncScopeGeneration = generation
	}
	return nil
}
