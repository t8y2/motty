package workbench

import (
	"bytes"
	"encoding/json"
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

// restoreDeviceSettings applies installation records kept alongside shared
// records in the configuration store (sync account and category selection).
func (state *State) restoreDeviceSettings(saved savedState) {
	state.restoreSync(saved.Sync)
	state.syncScope = migrateSyncScope(newSyncScope(saved.SyncExcluded), saved.SyncScopeGeneration)
}

// refreshSyncScopeFromStore picks up sync_excluded or sync_scope_generation
// written to the shared store by another session (such as another browser tab
// connected to the same relay) since this window last read or wrote them.
// Unsaved in-memory edits stay untouched when the store still matches base.
func (state *State) refreshSyncScopeFromStore() error {
	if !state.hasStore() {
		return nil
	}
	base := state.base()
	entries, _, err := state.store().Load()
	if err != nil {
		return err
	}
	excludedKey := configstore.Key{Kind: kindDeviceSetting, ID: "sync_excluded"}
	genKey := configstore.Key{Kind: kindDeviceSetting, ID: "sync_scope_generation"}
	var excludedPayload, genPayload []byte
	var hasExcluded, hasGen bool
	for _, entry := range entries {
		switch (configstore.Key{Kind: entry.Kind, ID: entry.ID}) {
		case excludedKey:
			excludedPayload, hasExcluded = entry.Payload, true
		case genKey:
			genPayload, hasGen = entry.Payload, true
		}
	}
	baseExcluded, hadExcluded := base.payloads[excludedKey]
	baseGen, hadGen := base.payloads[genKey]
	if hasExcluded == hadExcluded && bytes.Equal(excludedPayload, baseExcluded) &&
		hasGen == hadGen && bytes.Equal(genPayload, baseGen) {
		return nil
	}
	var excluded []syncCategory
	if hasExcluded {
		var envelope recordPayload
		if err := json.Unmarshal(excludedPayload, &envelope); err != nil {
			return err
		}
		if len(envelope.Data) > 0 {
			if err := json.Unmarshal(envelope.Data, &excluded); err != nil {
				return err
			}
		}
	}
	var generation int
	if hasGen {
		var envelope recordPayload
		if err := json.Unmarshal(genPayload, &envelope); err != nil {
			return err
		}
		if len(envelope.Data) > 0 {
			if err := json.Unmarshal(envelope.Data, &generation); err != nil {
				return err
			}
		}
	}
	rawScope := newSyncScope(excluded)
	state.syncScope = migrateSyncScope(rawScope, generation)
	if hasExcluded {
		base.payloads[excludedKey] = append([]byte(nil), excludedPayload...)
	} else {
		delete(base.payloads, excludedKey)
	}
	if hasGen {
		base.payloads[genKey] = append([]byte(nil), genPayload...)
	} else {
		delete(base.payloads, genKey)
	}
	if state.hasSaved() {
		last := state.lastSaved()
		last.SyncExcluded = rawScope.excludedCopy()
		last.SyncScopeGeneration = generation
	}
	return nil
}
