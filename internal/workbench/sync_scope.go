package workbench

import (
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
	syncCategoryHosts       syncCategory = "hosts"
	syncCategorySettings    syncCategory = "settings"
	syncCategoryNotes       syncCategory = "notes"
	syncCategorySnippets    syncCategory = "snippets"
	syncCategoryRoutes      syncCategory = "routes"
	syncCategoryForwards    syncCategory = "forwards"
	syncCategoryWorkspaces  syncCategory = "workspaces"
	syncCategoryCredentials syncCategory = "credentials"
	syncCategoryKeys        syncCategory = "keys"
	syncCategoryAI          syncCategory = "ai"
	syncCategoryRules       syncCategory = "rules"
	syncCategoryKnownHosts  syncCategory = "known-hosts"
)

// syncCategories is the selection in the order the settings page offers it.
var syncCategories = [...]syncCategory{
	syncCategoryHosts,
	syncCategorySettings,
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
	case kindSetting, "outbound-proxy":
		return syncCategorySettings, true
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
		return syncCategorySettings, true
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

// SyncScope is the exported installation sync-category filter shared with
// motty-relay so Web's embedded SFTP server enforces the exact same inbound
// and outbound category rules as desktop.
type SyncScope = syncScope

// NewSyncScope builds a SyncScope from saved excluded category names.
func NewSyncScope(excluded []string) SyncScope {
	cats := make([]syncCategory, 0, len(excluded))
	for _, name := range excluded {
		if name != "" {
			cats = append(cats, syncCategory(name))
		}
	}
	return newSyncScope(cats)
}

// Empty reports whether every known sync category is turned off.
func (scope syncScope) Empty() bool { return scope.empty() }

// AllowsRecord reports whether records of kind are exchanged under scope.
func (scope syncScope) AllowsRecord(kind string) bool { return scope.allowsRecord(kind) }

// AllowsSecret reports whether vault secret name is exchanged under scope.
func (scope syncScope) AllowsSecret(name string) bool { return scope.allowsSecret(name) }

// AllowsKnownHosts reports whether trusted SSH host keys are exchanged under scope.
func (scope syncScope) AllowsKnownHosts() bool { return scope.allowsKnownHosts() }

// FilterRecords keeps only records allowed by scope (excluding device settings).
func (scope syncScope) FilterRecords(records []configstore.Record) []configstore.Record {
	return scope.filterRecords(records)
}

// FilterSecrets keeps only vault secrets allowed by scope.
func (scope syncScope) FilterSecrets(secrets []vault.Secret) []vault.Secret {
	return scope.filterSecrets(secrets)
}

// ExcludedFromBackup reports whether secret name is a device-local sync/backup
// credential that must never be exchanged in backups or SFTP sync snapshots.
func ExcludedFromBackup(name string) bool { return excludedFromBackup(name) }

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
