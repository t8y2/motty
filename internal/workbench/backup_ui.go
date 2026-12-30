package workbench

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"motty/internal/backup"
	"motty/internal/cloudsync"
	"motty/internal/configstore"
	"motty/internal/gist"
	"motty/internal/i18n"
	"motty/internal/knownhosts"
	"motty/internal/sshconn"
	"motty/internal/syncrelay"
	"motty/internal/vault"
	"motty/internal/webdav"
)

// Backup and sync. A backup is the shared configuration, trusted host keys and
// saved passwords sealed in one file under a password the user chooses (package
// backup). It can be written to a file, or kept in the cloud (a WebDAV server,
// S3-compatible storage, a GitHub Gist, a Gitee snippet or a repository on a
// self-hosted git service such as Gitea or GitLab, all behind cloudsync.Store)
// and fetched from another computer. Sessions, the open layout and the cloud login
// itself stay on the computer they belong to.

// backupUiHits is the place of the controls this file paints.
var backupUiHits = tree.Feature("backup-ui")

var (
	hitBackupExport        = tree.ID(backupUiHits, "backup-export")
	hitBackupRestore       = tree.ID(backupUiHits, "backup-restore")
	hitSyncConfigure       = tree.ID(backupUiHits, "sync-configure")
	hitSyncConfigureS3     = tree.ID(backupUiHits, "sync-configure-s3")
	hitSyncConfigureGist   = tree.ID(backupUiHits, "sync-configure-gist")
	hitSyncConfigureGitee  = tree.ID(backupUiHits, "sync-configure-gitee")
	hitSyncConfigureGitea  = tree.ID(backupUiHits, "sync-configure-gitea")
	hitSyncConfigureGitLab = tree.ID(backupUiHits, "sync-configure-gitlab")
	hitSyncConfigureCNB    = tree.ID(backupUiHits, "sync-configure-cnb")
	hitSyncNow             = tree.ID(backupUiHits, "sync-now")
	hitSyncRestore         = tree.ID(backupUiHits, "sync-restore")
	hitSyncAuto            = tree.ID(backupUiHits, "sync-auto")
	// hitSyncCategories is the list of content switches; an item is its index in
	// syncCategories.
	hitSyncCategories = tree.Sub(backupUiHits, tree.Name("sync-category"))
)

const (
	webdavPasswordSecret   = "webdav:password"
	backupPasswordSecret   = "backup:password"
	syncCredentialIDSecret = "sync:credential-id"
	defaultSyncPath        = "motty/backup.mottybak"
	syncTimeout            = 90 * time.Second
)

// savedSync is the cloud service the installation syncs with: WebDAV by
// default, or the one Kind names. It is kept as an installation record so
// every window, and every browser using a relay, sees the same account; its
// passwords and tokens are in the saved-passwords vault.
type savedSync struct {
	Kind     string         `json:"kind,omitempty"` // "" is WebDAV
	URL      string         `json:"url"`
	User     string         `json:"user,omitempty"`
	Path     string         `json:"path,omitempty"`
	S3       *savedS3       `json:"s3,omitempty"`
	Gist     *savedGist     `json:"gist,omitempty"`
	Repofile *savedRepofile `json:"repofile,omitempty"`
	ETag     string         `json:"etag,omitempty"`
	LastSync string         `json:"last_sync,omitempty"`
	// Manual is set when the user turned automatic syncing off.
	Manual            bool `json:"manual,omitempty"`
	AllowInsecureHTTP bool `json:"allow_insecure_http,omitempty"`
	// CredentialID pairs this sync account with the matching sync:credential-id
	// record in the vault so authentication refuses stale or mismatched secrets.
	CredentialID string `json:"credential_id,omitempty"`
}

// syncState is the cloud service and what is known of the file on it.
type syncState struct {
	kind syncKind
	// url, user and path are the WebDAV server.
	url, user, path   string
	allowInsecureHTTP bool
	credentialID      string
	s3                s3Settings
	gist              gistSettings
	repofile          repofileSettings
	// etag identifies the version of the file this computer last uploaded or
	// downloaded, so an upload never replaces one it has not seen.
	etag string
	// retryTag is the version the last upload was conditioned on when the
	// server refused it. When a retry reads the same version back, the server
	// is refusing a conditional upload it cannot honor (a proxy that serves weak
	// entity tags but compares them strongly, say), so that retry sends the file
	// unconditionally instead of failing every upload after the first.
	retryTag string
	last     time.Time
	// working is set while a request is on its way.
	working bool
	// manual is set when syncing only happens when the user asks for it.
	manual bool
	// err is why the last sync did not go through, in words, or "".
	err string
	// again is set when something changed while a sync was running.
	again bool
	// retries counts failed syncs in a row, which sets how long the next retry
	// waits.
	retries int
	// waitingForVault is set when a sync could not read its passwords because
	// the vault is locked; unlocking it syncs.
	waitingForVault bool
	// timer is the one pending start of a sync, after a change or a failure.
	timer *time.Timer
	// holdBack is set while a restore from the server settles: the changes it
	// made are not a reason to sync.
	holdBack bool
	// staleCredentials is set when another session replaced or configured the
	// cloud sync service in the shared store, because this session's in-memory
	// vault may still hold credentials for a different service. Sync, cloud
	// restore, and credential reuse stay blocked until this session reloads.
	staleCredentials bool

	rowText, runText string
	runFor           time.Time
	textLanguage     i18n.Language
}

func sameSyncService(left, right syncState) bool {
	if left.configured() != right.configured() {
		return false
	}
	if !left.configured() {
		return true
	}
	if left.kind != right.kind {
		return false
	}
	switch left.kind {
	case syncS3:
		return left.s3 == right.s3
	case syncGist:
		return left.gist == right.gist
	case syncRepofile:
		return left.repofile == right.repofile
	default:
		return left.url == right.url && left.user == right.user && left.path == right.path
	}
}

func sameSyncAccountConfig(left, right syncState) bool {
	return sameSyncService(left, right) &&
		left.allowInsecureHTTP == right.allowInsecureHTTP &&
		left.credentialID == right.credentialID
}

func newSyncCredentialID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

// syncCredentialsMatchVault reports whether opened holds credentials belonging
// to state.sync. A bound account requires the exact matching sync:credential-id
// entry in the vault; an unbound legacy account is accepted only when the vault
// does not carry a binding for a different account.
func (state *State) syncCredentialsMatchVault(opened *vault.Vault) (bool, error) {
	if opened == nil {
		return false, nil
	}
	storedID, found, err := opened.Get(syncCredentialIDSecret)
	if err != nil {
		return false, err
	}
	if state.sync.credentialID == "" {
		return !found || storedID == "", nil
	}
	return found && storedID == state.sync.credentialID, nil
}

func (state *State) syncFormTargetChanged() bool {
	return state.syncFormOpen && !sameSyncAccountConfig(state.sync, state.syncFormTarget)
}

func (state *State) syncFormStale() bool {
	return state.sync.staleCredentials || state.syncFormTargetChanged()
}

func syncStateFromSaved(saved *savedSync) syncState {
	if saved == nil {
		return syncState{}
	}
	candidate := syncState{
		etag:              saved.ETag,
		manual:            saved.Manual,
		allowInsecureHTTP: saved.AllowInsecureHTTP,
		credentialID:      saved.CredentialID,
	}
	switch saved.Kind {
	case savedKindS3:
		if saved.S3 == nil {
			return syncState{}
		}
		candidate.kind, candidate.s3 = syncS3, saved.S3.settings()
	case savedKindGist:
		if saved.Gist == nil {
			return syncState{}
		}
		candidate.kind, candidate.gist = syncGist, saved.Gist.settings()
	case savedKindRepofile:
		if saved.Repofile == nil {
			return syncState{}
		}
		candidate.kind, candidate.repofile = syncRepofile, saved.Repofile.settings()
	default:
		candidate.url, candidate.user, candidate.path = saved.URL, saved.User, saved.Path
	}
	if !candidate.configured() {
		return syncState{}
	}
	if when, err := time.Parse(time.RFC3339, saved.LastSync); err == nil {
		candidate.last = when
	}
	return candidate
}

// restoreSync replaces the account this window syncs with. When another window
// updates metadata for the same service, the in-flight engine state carries on;
// when the service itself changes or is cleared, in-flight syncs and restores
// against the previous service are invalidated and cached labels are cleared.
// Because a peer session may have replaced the vault's credentials at the same
// time, switching to another service stops syncing until this session reloads.
func (state *State) restoreSync(saved *savedSync) {
	work := state.sync
	next := syncStateFromSaved(saved)
	if state.restoring {
		if state.options.Group != nil && state.options.Group.observeVaultSyncOnRestore(state.secrets.vault, next) && next.configured() {
			next.staleCredentials = true
		}
		state.sync = next
		return
	}
	if sameSyncService(work, next) && work.credentialID == next.credentialID {
		next.working, next.again, next.err = work.working, work.again, work.err
		next.retries, next.waitingForVault, next.holdBack = work.retries, work.waitingForVault, work.holdBack
		next.timer = work.timer
		next.staleCredentials = work.staleCredentials
		if work.configured() && work.allowInsecureHTTP != next.allowInsecureHTTP {
			state.stopSyncTimer()
			state.cancelProfileSync()
			state.syncEpoch++
			state.syncGeneration++
			next.working = false
			next.timer = nil
		}
		next.retryTag = work.retryTag
		next.runText, next.runFor = work.runText, work.runFor
		next.textLanguage = work.textLanguage
		state.sync = next
		return
	}
	state.stopSyncTimer()
	state.cancelProfileSync()
	if work.configured() {
		state.syncEpoch++
		state.syncGeneration++
	}
	if work.configured() || next.configured() {
		if state.options.Group != nil {
			state.options.Group.markVaultSyncStale(state.secrets.vault)
		}
		if next.configured() {
			next.staleCredentials = true
		}
	}
	state.sync = next
}

func (state *State) savedSyncValue() *savedSync {
	view := &state.sync
	if !view.configured() {
		return nil
	}
	saved := &savedSync{
		ETag:              view.etag,
		Manual:            view.manual,
		AllowInsecureHTTP: view.allowInsecureHTTP,
		CredentialID:      view.credentialID,
	}
	switch view.kind {
	case syncS3:
		saved.Kind, saved.S3 = savedKindS3, view.s3.saved()
	case syncGist:
		saved.Kind, saved.Gist = savedKindGist, view.gist.saved()
	case syncRepofile:
		saved.Kind, saved.Repofile = savedKindRepofile, view.repofile.saved()
	default:
		saved.URL, saved.User, saved.Path = view.url, view.user, view.path
	}
	if !view.last.IsZero() {
		saved.LastSync = view.last.UTC().Format(time.RFC3339)
	}
	return saved
}

// excludedFromBackup says whether a saved secret stays out of backups: the
// logins that reach the backup itself.
func excludedFromBackup(name string) bool {
	switch name {
	case webdavPasswordSecret, s3SecretName, gistTokenSecret, giteeTokenSecret, giteaTokenSecret, gitlabTokenSecret, cnbTokenSecret, backupPasswordSecret, syncCredentialIDSecret:
		return true
	}
	return false
}

// backupDocument gathers what a file backup holds: shared records, device-local
// shortcuts, trusted keys and saved passwords. A locked vault is
// reported as vault.ErrNeedsConversion, since the passwords cannot be read.
func (state *State) backupDocument() (backup.Document, error) {
	if state.appAccessBlocked() {
		return backup.Document{}, errAppLocked
	}
	if !state.flushNoteDraft() {
		return backup.Document{}, errors.New(state.noteText("Finish composing or resolve the note save error before backing up.", "请完成输入法输入或处理笔记保存错误后再备份。", "Перед резервным копированием завершите ввод текста или устраните ошибку сохранения заметки."))
	}
	state.save()
	if state.hasUnsavedNotes() {
		if state.notes.saveDetail != "" {
			return backup.Document{}, errors.New(state.noteSaveFailure())
		}
		return backup.Document{}, errors.New(state.notes.error)
	}
	if !state.hasStore() {
		return backup.Document{}, errors.New(state.messages.Tools.SyncErrNoStore)
	}
	records, err := state.store().Records()
	if err != nil {
		return backup.Document{}, err
	}
	records = withoutDeviceRecords(records)
	snapshot := state.snapshot()
	toolbarIndex := -1
	for index, record := range records {
		if record.Kind == kindSetting && record.ID == "toolbars" {
			toolbarIndex = index
			break
		}
	}
	if toolbarIndex < 0 || records[toolbarIndex].Deleted {
		data, err := json.Marshal(snapshot.Toolbars)
		if err != nil {
			return backup.Document{}, err
		}
		payload, err := json.Marshal(recordPayload{Data: data})
		if err != nil {
			return backup.Document{}, err
		}
		stamp, err := state.store().NextStamp()
		if err != nil {
			return backup.Document{}, err
		}
		record := configstore.Record{Kind: kindSetting, ID: "toolbars", Stamp: stamp, Payload: payload}
		if toolbarIndex < 0 {
			records = append(records, record)
		} else {
			records[toolbarIndex] = record
		}
	}
	document := backup.Document{Created: state.options.WallNow().UTC(), Device: state.store().Device(), Format: configFormat, Writer: configWriter(), Records: records}
	document.ShortcutPreferences = &backup.ShortcutPreferences{DefaultsGeneration: snapshot.ShortcutDefaultsGeneration, Shortcuts: make([]backup.Shortcut, 0, len(snapshot.Shortcuts))}
	for _, entry := range snapshot.Shortcuts {
		document.ShortcutPreferences.Shortcuts = append(document.ShortcutPreferences.Shortcuts, backup.Shortcut{Action: entry.Action, Key: entry.Key, Modifiers: entry.Modifiers})
	}
	data, err := knownhosts.New(state.options.KnownHostsPath).Read()
	if err != nil {
		return backup.Document{}, err
	}
	document.KnownHosts = string(data)
	if opened := state.secrets.vault; opened != nil {
		secrets, err := opened.Export()
		if err != nil {
			return backup.Document{}, err
		}
		for _, secret := range secrets {
			if !excludedFromBackup(secret.Name) {
				document.Secrets = append(document.Secrets, secret)
			}
		}
	}
	return document, nil
}

// backupErrorText says why a backup could not be made or opened.
func (state *State) backupErrorText(err error) string {
	m := state.messages.Tools
	switch {
	case errors.Is(err, backup.ErrWeakPassword):
		return m.BackupErrPasswordShort
	case errors.Is(err, backup.ErrWrongPassword):
		return m.BackupErrWrong
	case errors.Is(err, backup.ErrNotBackup):
		return m.BackupErrNotBackup
	case errors.Is(err, backup.ErrTooNew):
		return m.BackupErrTooNew
	case errors.Is(err, vault.ErrNeedsConversion):
		return m.BackupErrVault
	case errors.Is(err, vault.ErrTooLarge):
		return state.messages.VaultTooLarge
	case errors.Is(err, vault.ErrConflict):
		return state.messages.VaultConflict
	case errors.Is(err, cloudsync.ErrUnauthorized):
		// The service's own words (an S3 error code, GitHub's message) follow.
		if _, detail, found := strings.Cut(err.Error(), " ("); found {
			return m.SyncErrUnauthorized + " (" + detail
		}
		return m.SyncErrUnauthorized
	case errors.Is(err, gist.ErrNoCLI):
		return m.GistErrNoCLI
	case errors.Is(err, gist.ErrCLINotSignedIn):
		// gh's own words (which host, what to run) follow.
		if _, detail, found := strings.Cut(err.Error(), " ("); found {
			return m.GistErrCLISignedOut + " (" + detail
		}
		return m.GistErrCLISignedOut
	case errors.Is(err, cloudsync.ErrNotFound):
		return m.SyncErrNotFound
	case errors.Is(err, cloudsync.ErrChanged):
		return m.SyncErrChanged
	case errors.Is(err, cloudsync.ErrInsecure):
		return m.SyncErrInsecure
	case errors.Is(err, cloudsync.ErrTooLarge):
		if state.sync.kind == syncGist {
			if state.sync.gist.provider == gist.Gitee {
				return m.GiteeErrTooLarge
			}
			return m.GistErrTooLarge
		}
		return m.SyncErrTooLarge
	}
	return err.Error()
}

// partialRestoreError says a restore replaced the hosts and settings but not
// everything: a trusted key or a saved password could not be written. Message is
// what to show; the restore is not to be reported as a success.
type partialRestoreError struct{ message string }

func (err *partialRestoreError) Error() string { return err.message }

// applyBackup replaces the shared configuration, host keys and saved passwords
// with a backup's, keeping what was there in a safety copy. It returns an error
// before changing anything when the restore cannot go through, and a
// *partialRestoreError, with the hosts restored, when part of it could not.
func (state *State) applyBackup(document backup.Document) (hosts int, err error) {
	return state.applyBackupScope(document, syncScope{})
}

// applyBackupScope is applyBackup for a selection of what to restore: the
// records, passwords and host keys of a closed category are left as they are.
// A zero scope restores everything, which is what a backup file does.
func (state *State) applyBackupScope(document backup.Document, scope syncScope) (hosts int, err error) {
	return state.applyBackupScopeRestamp(document, scope, false)
}

// applyBackupScopeRestamp is applyBackupScope with the option to make the whole
// restored snapshot newer than every version already seen, so a later sync
// sends that snapshot instead of being overwritten by a newer server version.
func (state *State) applyBackupScopeRestamp(document backup.Document, scope syncScope, restamp bool) (hosts int, err error) {
	if state.appAccessBlocked() {
		return 0, errAppLocked
	}
	m := state.messages.Tools
	if len(state.sessions) > 0 {
		return 0, errors.New(m.BackupErrSessions)
	}
	if !state.hasStore() {
		return 0, errors.New(m.SyncErrNoStore)
	}
	if document.Format > configFormat {
		return 0, backup.ErrTooNew
	}
	opened := state.secrets.vault
	if len(document.Secrets) > 0 && opened != nil && opened.NeedsConversion() {
		return 0, vault.ErrNeedsConversion
	}

	if _, refused := holdableRecords(document.Records); refused > 0 {
		return 0, backup.ErrNotBackup
	}
	var entries, applied []configstore.Entry
	seen := map[configstore.Key]bool{}
	var tombstones []configstore.Key
	hasCLICollection := false
	for _, record := range document.Records {
		hasCLICollection = hasCLICollection || record.Kind == kindAICLIProvider
		key := configstore.Key{Kind: record.Kind, ID: record.ID}
		if seen[key] {
			return 0, backup.ErrNotBackup
		}
		seen[key] = true
		if record.Deleted {
			if restamp && scope.allowsRecord(record.Kind) {
				tombstones = append(tombstones, key)
			}
			continue
		}
		entry := configstore.Entry{Kind: record.Kind, ID: record.ID, Payload: record.Payload}
		entries = append(entries, entry)
		if scope.allowsRecord(record.Kind) {
			applied = append(applied, entry)
		}
	}
	_, _, err = joinState(entries, state.base().local)
	if err != nil {
		return 0, backup.ErrNotBackup
	}
	current, _, err := state.store().Load()
	if err != nil {
		return 0, err
	}
	live := map[configstore.Key]bool{}
	for _, entry := range applied {
		live[configstore.Key{Kind: entry.Kind, ID: entry.ID}] = true
	}
	change := configstore.Change{Writer: configWriter(), Restamp: restamp, Put: applied}
	deleted := map[configstore.Key]bool{}
	for _, entry := range current {
		key := configstore.Key{Kind: entry.Kind, ID: entry.ID}
		if !scope.allowsRecord(key.Kind) {
			continue // a closed category is not this restore's to replace
		}
		if key.Kind == kindAICLIProvider && !hasCLICollection {
			continue // legacy backups predate the independent CLI collection
		}
		if key.Kind == kindSetting && key.ID == "toolbars" && !seen[key] {
			// Earlier backups never carried these device-local preferences.
			// Absence keeps the destination's layout; an explicit toolbar
			// record, including a reset, is still applied.
			continue
		}
		if !live[key] {
			change.Delete = append(change.Delete, key)
			deleted[key] = true
		}
	}
	if restamp {
		for _, key := range tombstones {
			if !deleted[key] {
				change.Delete = append(change.Delete, key)
				deleted[key] = true
			}
		}
	}
	if _, err := state.store().Restore(change); err != nil {
		return 0, err
	}
	if err := state.reloadShared(); err != nil {
		return 0, &partialRestoreError{fmt.Sprintf(m.BackupFailedFmt, err)}
	}
	if preferences := document.ShortcutPreferences; preferences != nil {
		saved := make([]savedShortcut, 0, len(preferences.Shortcuts))
		for _, entry := range preferences.Shortcuts {
			saved = append(saved, savedShortcut{Action: entry.Action, Key: entry.Key, Modifiers: entry.Modifiers})
		}
		state.shortcuts = restoreShortcuts(saved, state.snippets.list...)
		if preferences.DefaultsGeneration < shortcutDefaultsGeneration && len(saved) > 0 {
			state.shortcuts.migrateChangedDefaults(func(chord keymap.Chord) bool { return state.snippetNamed(chord) != "" })
		}
		if err := state.saveWithResultMode(false); err != nil {
			return len(state.hosts), &partialRestoreError{fmt.Sprintf(m.BackupFailedFmt, err)}
		}
	}
	state.reloadOtherWindows()

	var incomplete error
	if scope.allowsKnownHosts() {
		if err := state.mergeKnownHosts(document.KnownHosts); err != nil {
			incomplete = &partialRestoreError{fmt.Sprintf(state.messages.Tools.BackupFailedFmt, err)}
		}
	}
	if opened != nil {
		var changes []vault.Change
		storedKeysChanged := false
		present := map[string]bool{}
		for _, secret := range document.Secrets {
			if excludedFromBackup(secret.Name) || !scope.allowsSecret(secret.Name) {
				continue
			}
			if secret.Deleted {
				if restamp {
					changes = append(changes, vault.Change{Name: secret.Name, Delete: true, Restamp: true})
				}
				continue
			}
			present[secret.Name] = true
			changes = append(changes, vault.Change{Name: secret.Name, Value: secret.Value, Restamp: restamp})
			storedKeysChanged = storedKeysChanged || sshconn.IsStoredKey(secret.Name)
		}
		if restamp {
			// A snapshot restore replaces the selected categories, not only the
			// names that happen to be in the snapshot.
			if exported, err := opened.Export(); err != nil {
				return len(state.hosts), &partialRestoreError{fmt.Sprintf(m.BackupSecretsFailedFmt, state.vaultErrorText(err))}
			} else {
				for _, secret := range exported {
					if secret.Deleted || excludedFromBackup(secret.Name) || !scope.allowsSecret(secret.Name) || present[secret.Name] {
						continue
					}
					changes = append(changes, vault.Change{Name: secret.Name, Delete: true, Restamp: true})
				}
			}
		}
		if err := opened.Apply(changes); err != nil {
			return len(state.hosts), &partialRestoreError{fmt.Sprintf(m.BackupSecretsFailedFmt, state.vaultErrorText(err))}
		}
		if storedKeysChanged {
			state.reloadStoredIdentities()
		}
		if len(changes) > 0 || len(scope.excluded) == 0 {
			// A backup made before secrets were kept under hosts has them under logins.
			// A restore of everything keeps doing this even when the backup carries no
			// password; a partial restore only when it actually wrote one.
			state.migrateSecretsToHosts(true)
		}
	}
	return len(state.hosts), incomplete
}

// observeRemoteStamps moves this computer's clock past the current server
// backup's versions, so a restored old snapshot stamped afterwards outranks
// them on every computer.
func (state *State) observeRemoteStamps(document backup.Document) {
	if !state.hasStore() {
		return
	}
	stamps := make([]configstore.Stamp, 0, len(document.Records)+len(document.Secrets))
	for _, record := range document.Records {
		if record.Kind != kindDeviceSetting {
			stamps = append(stamps, record.Stamp)
		}
	}
	for _, secret := range document.Secrets {
		stamps = append(stamps, configstore.Stamp(secret.Stamp))
	}
	if len(stamps) > 0 {
		_ = state.store().Observe(stamps...)
	}
}

// mergeKnownHosts adds the backup's trusted keys that this computer lacks;
// what it already trusts stays.
func (state *State) mergeKnownHosts(incoming string) error {
	return knownhosts.New(state.options.KnownHostsPath).Merge(incoming)
}

// --- file backup ---------------------------------------------------------

func (state *State) openExportBackup() {
	m := state.messages.Tools
	state.openForm(formDialog{
		title: m.BackupExportTitle, description: m.BackupExportDialogDescription, submit: m.BackupExportSave,
		run: (*State).runExportBackup,
	},
		formField{label: m.BackupPassword, placeholder: m.BackupPasswordPlaceholder, secure: true},
		formField{label: m.BackupPasswordConfirm, secure: true},
	)
}

func (state *State) runExportBackup(form *formDialog) string {
	m := state.messages.Tools
	password := form.value(0)
	switch {
	case len(password) < backup.MinPasswordLength:
		return m.BackupErrPasswordShort
	case password != form.value(1):
		return m.BackupErrPasswordMismatch
	}
	document, err := state.backupDocument()
	if err != nil {
		return state.backupErrorText(err)
	}
	sealed, err := backup.Seal(document, password)
	if err != nil {
		return state.backupErrorText(err)
	}
	options := app.SaveFileOptions{
		Title:            m.BackupSaveTitle,
		SuggestedName:    "motty-" + state.options.WallNow().Format("20060102") + ".mottybak",
		DefaultExtension: "mottybak",
		Filters:          []app.FileFilter{{Name: state.noteText("Motty backup", "Motty 备份", "Резервная копия Motty"), Pattern: "*.mottybak"}},
	}
	if state.options.SaveTo != nil {
		// A page's save dialog answers through a Promise, so the form closes
		// now and the sealed copy is written when the browser names the file.
		if err := state.options.SaveTo(options, func(sink *app.FileSink, err error) {
			state.aiPost(func(state *State) {
				state.finishBackupExport(sink, sealed, err)
			})
		}); err != nil {
			return fmt.Sprintf(m.BackupFailedFmt, err)
		}
		return ""
	}
	path, err := state.options.SaveFile(options)
	if errors.Is(err, app.ErrCanceled) || err == nil && path == "" {
		return ""
	}
	if err == nil {
		err = writePrivateAtomic(path, sealed)
	}
	if err != nil {
		return fmt.Sprintf(m.BackupFailedFmt, err)
	}
	state.status = fmt.Sprintf(m.BackupSavedFmt, path)
	return ""
}

// finishBackupExport writes the sealed copy into the file the page chose, or
// reports why it could not.
func (state *State) finishBackupExport(sink *app.FileSink, sealed []byte, err error) {
	m := state.messages.Tools
	if errors.Is(err, app.ErrCanceled) {
		return
	}
	if err != nil || sink == nil {
		if err == nil {
			err = errors.New("the save dialog gave no file")
		}
		state.showActionFailure(m.BackupSaveTitle, err, fmt.Sprintf(m.BackupFailedFmt, err))
		return
	}
	if err := sink.Write(sealed, func(writeErr error) {
		state.aiPost(func(state *State) {
			if writeErr != nil {
				_ = sink.Abort(func(error) {})
				state.showActionFailure(m.BackupSaveTitle, writeErr, fmt.Sprintf(m.BackupFailedFmt, writeErr))
				return
			}
			_ = sink.Close(func(closeErr error) {
				if closeErr != nil {
					state.aiPost(func(state *State) {
						state.showActionFailure(m.BackupSaveTitle, closeErr, fmt.Sprintf(m.BackupFailedFmt, closeErr))
					})
					return
				}
				state.aiPost(func(state *State) {
					state.status = fmt.Sprintf(m.BackupSavedFmt, sink.Name())
				})
			})
		})
	}); err != nil {
		state.showActionFailure(m.BackupSaveTitle, err, fmt.Sprintf(m.BackupFailedFmt, err))
	}
}

func (state *State) openRestoreBackup() {
	m := state.messages.Tools
	if len(state.sessions) > 0 {
		state.showActionWarning(m.BackupRestoreTitle, m.BackupErrSessions)
		return
	}
	state.pickFileContentLimited(app.OpenFileOptions{
		Title:   m.BackupPickerTitle,
		Filters: []app.FileFilter{{Name: state.noteText("Motty backup", "Motty 备份", "Резервная копия Motty"), Pattern: "*.mottybak"}},
	}, backup.MaxSize, func(_ string, data []byte, tooLarge bool, err error) {
		switch {
		case errors.Is(err, app.ErrCanceled):
			return
		case tooLarge:
			state.showFileReadFailure(m.BackupRestoreTitle, backup.ErrTooLarge, state.messages.ActionFeedback.BackupTooLarge)
			return
		case isPickedFileReadError(err):
			state.showFileReadFailure(m.BackupRestoreTitle, err, state.messages.ActionFeedback.ReadFailed)
			return
		case err != nil:
			state.showActionFailure(m.BackupRestoreTitle, err, state.messages.ActionFeedback.FilePickerFailed)
			return
		}
		state.openForm(formDialog{
			title: m.BackupRestoreTitle, description: m.BackupRestoreDescription, submit: m.BackupRestoreConfirm, danger: true,
			run: func(state *State, form *formDialog) string {
				document, err := backup.Open(data, form.value(0))
				if err != nil {
					return state.backupErrorText(err)
				}
				hosts, err := state.applyBackup(document)
				var partial *partialRestoreError
				switch {
				case errors.As(err, &partial):
					state.status = partial.message
				case err != nil:
					return state.backupErrorText(err)
				default:
					state.status = fmt.Sprintf(state.messages.Tools.BackupRestoredFmt, hosts)
				}
				return ""
			},
		}, formField{label: m.BackupPassword, secure: true})
	})
}

// --- WebDAV --------------------------------------------------------------

func (state *State) openSyncConfigure() {
	m := state.messages.Tools
	state.syncFormTarget, state.syncFormOpen = state.sync, true
	form := state.openForm(formDialog{
		title: m.SyncDialogTitle, description: m.SyncDialogDescription, submit: m.SyncSave,
		run:        (*State).runSyncConfigure,
		test:       (*State).runWebdavFormTest,
		checkLabel: m.SyncAllowInsecureHTTP, checkDescription: m.SyncInsecureHTTPDescription,
		checked: state.sync.kind == syncWebDAV && state.sync.allowInsecureHTTP,
	},
		formField{label: m.SyncURL, placeholder: "https://dav.example.com/dav"},
		formField{label: m.SyncUser},
		formField{label: m.SyncPassword, secure: true},
		formField{label: m.SyncPath, placeholder: defaultSyncPath, path: true},
		formField{label: m.BackupPassword, placeholder: m.BackupPasswordPlaceholder, secure: true},
	)
	form.set(0, state.sync.url)
	form.set(1, state.sync.user)
	form.set(3, state.sync.path)
}

func (state *State) runSyncConfigure(form *formDialog) string {
	m := state.messages.Tools
	address := strings.TrimSpace(form.value(0))
	if address == "" {
		return state.clearSync()
	}
	user, path := strings.TrimSpace(form.value(1)), strings.TrimSpace(form.value(3))
	if path == "" {
		path = defaultSyncPath
	}
	webdavPassword, backupPassword := form.value(2), form.value(4)
	if user == "" {
		return m.SyncErrFields
	}
	if backupPassword != "" && len(backupPassword) < backup.MinPasswordLength {
		return m.BackupErrPasswordShort
	}
	if _, err := webdav.New(webdav.Config{URL: address, User: user, Password: "x", Path: path, AllowInsecureHTTP: form.checked}, nil); err != nil {
		return webdavAddressError(m, err)
	}
	if err := state.refreshSyncScopeFromStore(); err != nil {
		return state.backupErrorText(err)
	}
	if state.syncFormTargetChanged() {
		return m.SyncErrAccountChanged
	}
	sameTarget := !state.sync.staleCredentials && state.sync.kind == syncWebDAV &&
		state.sync.url == address && state.sync.user == user && state.sync.path == path
	if webdavPassword == "" && !(sameTarget && state.hasSyncSecret(webdavPasswordSecret)) {
		if state.sync.staleCredentials {
			return m.SyncErrAccountChanged
		}
		return m.SyncErrFields
	}
	if backupPassword == "" && !(sameTarget && state.hasSyncSecret(backupPasswordSecret)) {
		if state.sync.staleCredentials {
			return m.SyncErrAccountChanged
		}
		return m.SyncErrFields
	}
	return state.commitSyncConfigure(
		syncState{kind: syncWebDAV, url: address, user: user, path: path, allowInsecureHTTP: form.checked},
		webdavPasswordSecret, webdavPassword, backupPassword,
	)
}

// commitSyncConfigure saves newly entered sync credentials and account settings
// together through Vault.ApplyWithCommit. If another session modified the vault
// or changed the account while this form was open, this session refuses to
// overwrite the peer's secrets; a reloaded session with a matching vault may
// recover from a binding mismatch by supplying full fresh credentials.
func (state *State) commitSyncConfigure(next syncState, secretName, secret, backupPassword string) string {
	m := state.messages.Tools
	fullCredentials := (secretName == "" || secret != "") && backupPassword != ""
	switch {
	case state.appAccessBlocked():
		return state.backupErrorText(errAppLocked)
	case state.saveBlocked:
		if state.modal == modalNone {
			state.modal = modalStateNotice
		}
		return fmt.Sprintf(state.messages.StatusSaveFailedFmt, errors.New("configuration was written by a newer build"))
	case !state.hasStore() || state.pauseSave > 0:
		return m.SyncErrNoStore
	case state.syncFormTargetChanged():
		return m.SyncErrAccountChanged
	case state.sync.staleCredentials && !fullCredentials:
		return m.SyncErrAccountChanged
	}
	opened := state.secrets.vault
	if opened == nil {
		return m.SyncErrNeedsVault
	}
	credID, idErr := newSyncCredentialID()
	if idErr != nil {
		return fmt.Sprintf(state.messages.VaultSaveFailedFmt, state.vaultErrorText(idErr))
	}
	buildChanges := func(current syncState) []vault.Change {
		var changes []vault.Change
		if oldName := current.secretName(); oldName != "" && !sameSyncService(current, next) && (next.kind != current.kind || next.secretName() != oldName) {
			changes = append(changes, vault.Change{Name: oldName, Delete: true})
		}
		if secretName != "" && secret != "" {
			changes = append(changes, vault.Change{Name: secretName, Value: secret})
		}
		if backupPassword != "" {
			changes = append(changes, vault.Change{Name: backupPasswordSecret, Value: backupPassword})
		}
		changes = append(changes, vault.Change{Name: syncCredentialIDSecret, Value: credID})
		return changes
	}
	attempt := func() (commitErr, err error) {
		state.settleSaves()
		beforeSaved := *state.lastSaved()
		prev := state.sync
		changes := buildChanges(prev)
		commit := func() error {
			updated := next
			if sameSyncService(prev, next) {
				updated = prev
				updated.allowInsecureHTTP = next.allowInsecureHTTP
			} else {
				updated.working = false
			}
			updated.credentialID = credID
			updated.staleCredentials = false
			updated.rowText = ""
			state.sync = updated
			if saveErr := state.saveWithResultWithoutRefresh(); saveErr != nil {
				state.sync = prev
				commitErr = saveErr
				return saveErr
			}
			return nil
		}
		err = opened.ApplyWithCommit(changes, commit)
		if err == nil {
			if prev.timer != nil {
				prev.timer.Stop()
			}
			state.stopSyncTimer()
			state.cancelProfileSync()
			state.syncEpoch++
			state.syncGeneration++
			state.sync.working = false
			state.sync.runText = ""
			state.syncFormOpen = false
			fields := changedSavedFields(beforeSaved, *state.lastSaved())
			state.configurationSaved(fields, false, false)
			if state.options.Group != nil {
				state.options.Group.syncAccountSaved(state)
			}
			state.sshSyncFlush()
		}
		return commitErr, err
	}

	beforeBaseSync := append([]byte(nil), state.base().payloads[syncAccountKey]...)
	_, beforeHadBaseSync := state.base().payloads[syncAccountKey]
	_, beforeOpaqueSync := state.base().opaque[syncAccountKey]

	commitErr, err := attempt()
	if errors.Is(commitErr, configstore.ErrConflict) && !errors.Is(err, vault.ErrRollbackFailed) && !errors.Is(err, vault.ErrConflict) {
		if refreshErr := state.refreshShared(); refreshErr != nil {
			return fmt.Sprintf(state.messages.StatusSaveFailedFmt, errors.Join(commitErr, refreshErr))
		}
		afterBaseSync, afterHadBaseSync := state.base().payloads[syncAccountKey]
		_, afterOpaqueSync := state.base().opaque[syncAccountKey]
		accountChanged := afterOpaqueSync != beforeOpaqueSync || afterHadBaseSync != beforeHadBaseSync
		if !accountChanged && !bytes.Equal(afterBaseSync, beforeBaseSync) {
			beforeSaved, beforeDecErr := decodeSyncAccountPayload(beforeBaseSync, beforeHadBaseSync)
			afterSaved, afterDecErr := decodeSyncAccountPayload(afterBaseSync, afterHadBaseSync)
			accountChanged = beforeDecErr != nil || afterDecErr != nil ||
				!sameSyncAccountConfig(syncStateFromSaved(beforeSaved), syncStateFromSaved(afterSaved))
		}
		if !accountChanged && !state.sync.staleCredentials {
			// Only an unrelated record (such as a host edit) or same-account
			// sync progress changed; retry once against the refreshed base.
			if (secretName != "" && secret == "" && !(sameSyncService(state.sync, next) && state.hasSyncSecret(secretName))) ||
				(backupPassword == "" && !(sameSyncService(state.sync, next) && state.hasSyncSecret(backupPasswordSecret))) {
				return fmt.Sprintf(state.messages.StatusSaveFailedFmt, commitErr)
			}
			commitErr, err = attempt()
			if errors.Is(commitErr, configstore.ErrConflict) {
				_ = state.refreshShared()
			}
		}
	}
	if err != nil {
		if errors.Is(err, vault.ErrConflict) || errors.Is(err, vault.ErrRollbackFailed) {
			_ = state.refreshShared()
			if errors.Is(err, vault.ErrRollbackFailed) && state.sync.configured() {
				state.sync.staleCredentials = true
				if state.options.Group != nil {
					state.options.Group.markVaultSyncStale(opened)
				}
			}
			if state.sync.staleCredentials {
				return m.SyncErrAccountChanged
			}
		}
		if commitErr != nil {
			return fmt.Sprintf(state.messages.StatusSaveFailedFmt, commitErr)
		}
		if errors.Is(err, vault.ErrNeedsConversion) {
			return m.BackupErrVault
		}
		return fmt.Sprintf(state.messages.VaultSaveFailedFmt, state.vaultErrorText(err))
	}
	state.testSync()
	return ""
}

// webdavAddressError says what is wrong with a server address. The error from
// webdav.New quotes the address, which may carry a password the user typed into
// it (https://user:secret@host), so it is never shown.
func webdavAddressError(m i18n.ToolsMessages, err error) string {
	if errors.Is(err, cloudsync.ErrInsecure) {
		return m.SyncErrInsecure
	}
	return m.SyncErrAddress
}

func (state *State) clearSync() string {
	m := state.messages.Tools
	switch {
	case state.appAccessBlocked():
		return state.backupErrorText(errAppLocked)
	case state.saveBlocked:
		if state.modal == modalNone {
			state.modal = modalStateNotice
		}
		return fmt.Sprintf(state.messages.StatusSaveFailedFmt, errors.New("configuration was written by a newer build"))
	case !state.hasStore() || state.pauseSave > 0:
		return m.SyncErrNoStore
	}
	if err := state.refreshSyncScopeFromStore(); err != nil {
		return state.backupErrorText(err)
	}
	if state.syncFormTargetChanged() {
		return m.SyncErrAccountChanged
	}
	deleteChanges := []vault.Change{
		{Name: webdavPasswordSecret, Delete: true},
		{Name: s3SecretName, Delete: true},
		{Name: gistTokenSecret, Delete: true},
		{Name: giteeTokenSecret, Delete: true},
		{Name: giteaTokenSecret, Delete: true},
		{Name: gitlabTokenSecret, Delete: true},
		{Name: cnbTokenSecret, Delete: true},
		{Name: backupPasswordSecret, Delete: true},
		{Name: syncCredentialIDSecret, Delete: true},
	}
	opened := state.secrets.vault
	if state.sync.staleCredentials {
		if opened == nil || opened.Len() == 0 {
			return m.SyncErrAccountChanged
		}
		hasAnySyncSecret := false
		for _, ch := range deleteChanges {
			if _, found, err := opened.Get(ch.Name); err == nil && found {
				hasAnySyncSecret = true
				break
			}
		}
		if !hasAnySyncSecret {
			return m.SyncErrAccountChanged
		}
	}
	attempt := func() (commitErr, err error) {
		state.settleSaves()
		beforeSaved := *state.lastSaved()
		prev := state.sync
		commitClear := func() error {
			state.sync = syncState{}
			if saveErr := state.saveWithResultWithoutRefresh(); saveErr != nil {
				state.sync = prev
				commitErr = saveErr
				return saveErr
			}
			return nil
		}
		if opened != nil && opened.Len() > 0 {
			err = opened.ApplyWithCommit(deleteChanges, commitClear)
		} else {
			err = commitClear()
		}
		if err == nil {
			if prev.timer != nil {
				prev.timer.Stop()
			}
			state.stopSyncTimer()
			state.cancelProfileSync()
			state.syncEpoch++
			state.syncGeneration++
			state.syncFormOpen = false
			fields := changedSavedFields(beforeSaved, *state.lastSaved())
			state.configurationSaved(fields, false, false)
			if state.options.Group != nil {
				state.options.Group.syncAccountSaved(state)
			}
			state.sshSyncFlush()
		}
		return commitErr, err
	}

	beforeBaseSync := append([]byte(nil), state.base().payloads[syncAccountKey]...)
	_, beforeHadBaseSync := state.base().payloads[syncAccountKey]
	_, beforeOpaqueSync := state.base().opaque[syncAccountKey]

	commitErr, err := attempt()
	if errors.Is(commitErr, configstore.ErrConflict) && !errors.Is(err, vault.ErrRollbackFailed) && !errors.Is(err, vault.ErrConflict) {
		if refreshErr := state.refreshShared(); refreshErr != nil {
			return fmt.Sprintf(state.messages.StatusSaveFailedFmt, errors.Join(commitErr, refreshErr))
		}
		afterBaseSync, afterHadBaseSync := state.base().payloads[syncAccountKey]
		_, afterOpaqueSync := state.base().opaque[syncAccountKey]
		accountChanged := afterOpaqueSync != beforeOpaqueSync || afterHadBaseSync != beforeHadBaseSync
		if !accountChanged && !bytes.Equal(afterBaseSync, beforeBaseSync) {
			beforeSaved, beforeDecErr := decodeSyncAccountPayload(beforeBaseSync, beforeHadBaseSync)
			afterSaved, afterDecErr := decodeSyncAccountPayload(afterBaseSync, afterHadBaseSync)
			accountChanged = beforeDecErr != nil || afterDecErr != nil ||
				!sameSyncAccountConfig(syncStateFromSaved(beforeSaved), syncStateFromSaved(afterSaved))
		}
		if !accountChanged && !state.sync.staleCredentials {
			commitErr, err = attempt()
			if errors.Is(commitErr, configstore.ErrConflict) {
				_ = state.refreshShared()
			}
		}
	}
	if err != nil {
		if errors.Is(err, vault.ErrConflict) || errors.Is(err, vault.ErrRollbackFailed) {
			_ = state.refreshShared()
			if errors.Is(err, vault.ErrRollbackFailed) && state.sync.configured() {
				state.sync.staleCredentials = true
				if state.options.Group != nil {
					state.options.Group.markVaultSyncStale(opened)
				}
			}
			if state.sync.staleCredentials {
				return m.SyncErrAccountChanged
			}
		}
		if commitErr != nil {
			return fmt.Sprintf(state.messages.StatusSaveFailedFmt, commitErr)
		}
		if errors.Is(err, vault.ErrNeedsConversion) {
			return m.BackupErrVault
		}
		return fmt.Sprintf(state.messages.VaultSaveFailedFmt, state.vaultErrorText(err))
	}
	return ""
}

// syncLogin builds the store a request to the cloud needs. It reports false,
// with the reason on the status line, when the passwords cannot be read; a
// locked vault asks for its password and runs retry once it is given. A quiet
// login, for a sync nobody asked for, never opens a dialog: it keeps the reason
// for the settings page and waits for the vault to be unlocked.
func (state *State) syncLogin(retry func(), quiet bool) (store cloudsync.Store, backupPassword string, ok bool) {
	m := state.messages.Tools
	opened := state.secrets.vault
	fail := func(text string) (cloudsync.Store, string, bool) {
		if quiet {
			state.sync.err, state.sync.runText = text, ""
		} else {
			state.status = text
		}
		return nil, "", false
	}
	if state.sync.staleCredentials {
		return fail(m.SyncErrAccountChanged)
	}
	if browserPlatform() && state.sync.kind == syncGist && state.sync.gist.cli {
		return fail(m.GistErrFields)
	}
	if !state.sync.configured() || opened == nil {
		return fail(m.SyncErrNeedsVault)
	}
	if opened.NeedsConversion() {
		if quiet {
			state.sync.waitingForVault = true
			return fail(m.BackupErrVault)
		}
		state.openVaultUnlock(nil, retry)
		return nil, "", false
	}
	if quiet {
		switch err := state.tryLoadVaultIdentities(); {
		case errors.Is(err, vault.ErrKeystoreLocked):
			// A background sync must not show an unlock prompt. It runs when
			// the user unlocks the store for something else.
			state.sync.waitingForVault = true
			state.sync.err, state.sync.runText = "", ""
			return nil, "", false
		case err != nil && !errors.Is(err, vault.ErrUnavailable):
			return fail(fmt.Sprintf(m.SyncFailedFmt, state.vaultErrorText(err)))
		}
		if !opened.KeyLoaded() {
			return fail(state.sync.fieldsError(m))
		}
	} else if err := state.loadVaultIdentities(); err != nil {
		return fail(fmt.Sprintf(m.SyncFailedFmt, state.vaultErrorText(err)))
	}
	var secret string
	foundSecret := true // a service with no secret (the GitHub CLI login) has none to miss
	var err error
	if name := state.sync.secretName(); name != "" {
		secret, foundSecret, err = opened.Get(name)
	}
	if err == nil {
		var foundBackup bool
		backupPassword, foundBackup, err = opened.Get(backupPasswordSecret)
		foundSecret = foundSecret && foundBackup
	}
	if err != nil || !foundSecret {
		if err != nil {
			return fail(fmt.Sprintf(m.SyncFailedFmt, state.vaultErrorText(err)))
		}
		return fail(state.sync.fieldsError(m))
	}
	matched, err := state.syncCredentialsMatchVault(opened)
	if err != nil {
		return fail(fmt.Sprintf(m.SyncFailedFmt, state.vaultErrorText(err)))
	}
	if !matched {
		state.sync.staleCredentials = true
		if state.options.Group != nil {
			state.options.Group.markVaultSyncStale(opened)
		}
		return fail(m.SyncErrAccountChanged)
	}
	store, err = state.sync.newStore(secret)
	if err != nil {
		return fail(fmt.Sprintf(m.SyncFailedFmt, state.backupErrorText(err)))
	}
	state.sync.waitingForVault = false
	return store, backupPassword, true
}

// syncFailed ends a sync that did not go through. The reason stays on the
// settings page; a failure that waiting could cure (the network) is tried again
// later, one that needs the user (a wrong password) is not.
func (state *State) syncFailed(err error) {
	state.sync.working = false
	state.sync.err = state.backupErrorText(err)
	state.status = fmt.Sprintf(state.messages.Tools.SyncFailedFmt, state.sync.err)
	state.sync.retryTag = ""
	state.sync.runText = ""
	if state.sync.manual || state.sync.staleCredentials || !syncRetryable(err) {
		return
	}
	state.sync.retries++
	state.armSyncTimer(min(state.syncRetryBase<<(state.sync.retries-1), syncRetryMax))
}

// testSync checks the server in the background and says so on the status line.
func (state *State) testSync() {
	if err := state.refreshSyncScopeFromStore(); err != nil {
		state.status = state.backupErrorText(err)
		return
	}
	store, _, ok := state.syncLogin(state.testSync, false)
	if !ok {
		return
	}
	epoch := state.syncEpoch
	generation := state.syncGeneration
	state.status = state.messages.Tools.SyncWorking
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), syncTimeout)
		defer cancel()
		err := store.Test(ctx)
		state.aiPost(func(state *State) {
			if refreshErr := state.refreshSyncScopeFromStore(); refreshErr != nil {
				return
			}
			if state.syncEpoch != epoch || state.syncGeneration != generation || state.sync.staleCredentials {
				return
			}
			if err != nil {
				state.syncFailed(err)
				return
			}
			state.status = state.messages.Tools.SyncTestOK
			state.scheduleSync() // a service just set up has not been synced yet
		})
	}()
}

// runWebdavFormTest tests the WebDAV login exactly as typed, without saving
// it. A blank password falls back to the saved one only when the form still
// targets the exact current service and vault credential revision. The result
// returns to this open form; stale results after Cancel are dropped.
func (state *State) runWebdavFormTest(form *formDialog) string {
	m := state.messages.Tools
	address := strings.TrimSpace(form.value(0))
	user, path := strings.TrimSpace(form.value(1)), strings.TrimSpace(form.value(3))
	if path == "" {
		path = defaultSyncPath
	}
	if user == "" {
		return m.SyncErrFields
	}
	if _, err := webdav.New(webdav.Config{URL: address, User: user, Password: "x", Path: path, AllowInsecureHTTP: form.checked}, nil); err != nil {
		return webdavAddressError(m, err)
	}
	if err := state.refreshSyncScopeFromStore(); err != nil {
		return state.backupErrorText(err)
	}
	if state.syncFormTargetChanged() {
		return m.SyncErrAccountChanged
	}
	password := form.value(2)
	if password == "" {
		if state.sync.staleCredentials {
			return m.SyncErrAccountChanged
		}
		sameTarget := state.sync.kind == syncWebDAV &&
			state.sync.url == address && state.sync.user == user && state.sync.path == path
		if !sameTarget || !state.hasSyncSecret(webdavPasswordSecret) {
			if state.sync.staleCredentials {
				return m.SyncErrAccountChanged
			}
			return m.SyncErrFields
		}
		secret, found, err := state.secrets.vault.Get(webdavPasswordSecret)
		if err != nil {
			return state.backupErrorText(err)
		}
		if !found {
			return m.SyncErrFields
		}
		password = secret
	}
	client, err := openSyncStore(syncrelay.Config{DAV: &webdav.Config{URL: address, User: user, Password: password, Path: path, AllowInsecureHTTP: form.checked}})
	if err != nil {
		return webdavAddressError(m, err)
	}
	serial := state.formSerial
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), syncTimeout)
		defer cancel()
		preparer, ok := client.(interface{ Prepare(context.Context) error })
		var err error
		if ok {
			err = preparer.Prepare(ctx)
		} else {
			err = client.Test(ctx)
		}
		state.aiPost(func(state *State) { state.finishFormTest(serial, err) })
	}()
	return ""
}

// openSyncRestore asks before replacing this computer's shared state with the
// server's. Whatever was changed here and never synced is lost, except for the
// safety copy in .before-restore; the cloud login and this window's layout stay
// as they are.
func (state *State) openSyncRestore() {
	m := state.messages.Tools
	if state.sync.working {
		return
	}
	if err := state.refreshSyncScopeFromStore(); err != nil {
		state.status = state.backupErrorText(err)
		return
	}
	if !state.sync.configured() || state.sync.working {
		return
	}
	if state.sync.staleCredentials {
		state.status = m.SyncErrAccountChanged
		return
	}
	if len(state.sessions) > 0 {
		state.showActionWarning(m.SyncRestoreTitle, m.BackupErrSessions)
		return
	}
	if state.syncScope.empty() {
		state.status = m.SyncErrNothingSelected
		return
	}
	store, password, ok := state.syncLogin(func() { state.openSyncRestore() }, false)
	if !ok {
		return
	}
	epoch := state.syncEpoch
	versioned, ok := store.(cloudsync.VersionedStore)
	if !ok {
		state.openSyncRestoreDialog(store, password, epoch, nil)
		return
	}
	// Asking for the copies is a request of its own; the dialog opens when it
	// answers. A service that cannot list them still restores its newest backup.
	state.status = m.SyncRestoreVersions
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), syncTimeout)
		defer cancel()
		versions, err := versioned.Versions(ctx)
		state.aiPost(func(state *State) {
			if state.status == m.SyncRestoreVersions {
				state.status = ""
			}
			refreshErr := state.refreshSyncScopeFromStore()
			if state.syncEpoch != epoch || state.sync.working || state.sync.staleCredentials {
				return
			}
			if refreshErr != nil {
				state.status = state.backupErrorText(refreshErr)
				return
			}
			if err != nil {
				versions = nil
			}
			state.openSyncRestoreDialog(store, password, epoch, versions)
		})
	}()
}

// restoreVersionChoice is one row of the restore dialog's version picker: the
// text the user sees and the copy it names ("" is the newest backup).
type restoreVersionChoice struct{ label, id string }

// restoreVersionChoices puts the newest backup first, then every older copy the
// service kept, each named by when it was made.
func (state *State) restoreVersionChoices(versions []cloudsync.Version) []restoreVersionChoice {
	m := state.messages.Tools
	if len(versions) == 0 {
		return nil
	}
	choices := []restoreVersionChoice{{label: m.SyncRestoreLatest}}
	seen := map[string]bool{m.SyncRestoreLatest: true}
	for _, version := range versions {
		label := m.SyncRestoreVersionUnknown
		if !version.When.IsZero() {
			label = version.When.Local().Format("2006-01-02 15:04:05")
		}
		base := label
		for index := 2; seen[label]; index++ {
			label = fmt.Sprintf("%s (%d)", base, index)
		}
		seen[label] = true
		choices = append(choices, restoreVersionChoice{label: label, id: version.ID})
	}
	return choices
}

// openSyncRestoreDialog asks before replacing this computer's shared state with
// the server's: the newest backup, or an older copy the service kept.
func (state *State) openSyncRestoreDialog(store cloudsync.Store, password string, epoch uint32, versions []cloudsync.Version) {
	m := state.messages.Tools
	choices := state.restoreVersionChoices(versions)
	var fields []formField
	if len(choices) > 0 {
		labels := make([]string, len(choices))
		for index, choice := range choices {
			labels[index] = choice.label
		}
		fields = append(fields, formField{label: m.SyncRestoreVersion, choices: labels})
	}
	form := state.openForm(formDialog{
		title: m.SyncRestoreTitle, description: m.SyncRestoreWarning, submit: m.SyncRestoreConfirm, danger: true,
		run: func(state *State, form *formDialog) string {
			versionID := ""
			if len(choices) > 0 {
				selected := form.value(0)
				found := false
				for _, choice := range choices {
					if choice.label == selected {
						versionID, found = choice.id, true
						break
					}
				}
				if !found {
					return m.SyncRestoreVersionInvalid
				}
			}
			return state.runSyncRestore(store, password, epoch, versionID)
		},
	}, fields...)
	if len(choices) > 0 {
		form.set(0, choices[0].label)
	}
}

// runSyncRestore reads the remote backup and applies it on the window thread.
// The dialog may have been open while a sync started or the service was changed;
// store and epoch are the service the user confirmed. An empty versionID reads
// the newest backup; otherwise the named older copy is read.
func (state *State) runSyncRestore(store cloudsync.Store, password string, epoch uint32, versionID string) string {
	m := state.messages.Tools
	refreshErr := state.refreshSyncScopeFromStore()
	if state.syncEpoch != epoch {
		return m.SyncRestoreChanged
	}
	if refreshErr != nil {
		return state.backupErrorText(refreshErr)
	}
	switch {
	case state.sync.staleCredentials:
		return m.SyncErrAccountChanged
	case state.sync.working:
		return m.SyncWorking
	case state.syncScope.empty():
		return m.SyncErrNothingSelected
	case len(state.sessions) > 0:
		return m.BackupErrSessions
	}
	ctx, cancel := context.WithTimeout(context.Background(), syncTimeout)
	state.cancelSync = cancel
	state.sync.working, state.sync.runText = true, ""
	state.status = m.SyncWorking
	go func() {
		defer cancel()
		var data []byte
		tag := ""
		var latest backup.Document
		var err error
		if versionID != "" {
			versioned, ok := store.(cloudsync.VersionedStore)
			if !ok {
				err = errors.New(m.SyncErrVersionsUnavailable)
			} else {
				// Read the current server version too, only to move this
				// computer's clock past it before the old snapshot is stamped.
				if latestData, _, latestErr := store.Get(ctx); latestErr == nil {
					latest, _ = backup.Open(latestData, password)
				}
				data, err = versioned.GetVersion(ctx, versionID)
			}
		} else {
			data, tag, err = store.Get(ctx)
		}
		var remote backup.Document
		if err == nil {
			remote, err = backup.Open(data, password)
		}
		state.aiPost(func(state *State) { state.finishSyncRestore(epoch, remote, tag, err, versionID != "", latest) })
	}()
	return ""
}

// finishSyncRestore replaces the shared state only after the whole backup has
// arrived and opened, and only if the service is still the one it came from.
//
// A restore is one direction, so it does not start a sync of its own. It cannot
// promise that nothing is uploaded afterwards: the records it wrote carry new
// stamps, and the next sync, after any later change or at the next start, sends
// the ones that differ from the server's. That is the same data; what it can do
// is not surprise the user with an upload a few seconds after asking to restore.
func (state *State) finishSyncRestore(epoch uint32, remote backup.Document, tag string, err error, restamp bool, latest backup.Document) {
	// Settle any pending async saves and pick up peer account/scope updates
	// before checking syncEpoch so a delayed download from a replaced service
	// cannot overwrite the active service's state or ETag.
	refreshErr := state.refreshSyncScopeFromStore()
	if state.syncEpoch != epoch || state.sync.staleCredentials {
		// The service was changed or cleared while the download ran; the new one
		// owns the working flag and nothing of this belongs to it.
		state.status = state.messages.Tools.SyncRestoreChanged
		return
	}
	state.cancelSync = nil
	state.sync.working, state.sync.runText = false, ""
	again := state.sync.again
	state.sync.again = false
	fail := func(message string) {
		state.sync.err = message
		state.status = fmt.Sprintf(state.messages.Tools.SyncFailedFmt, message)
		if again {
			state.scheduleSync() // something changed here while the restore ran
		}
	}
	if err != nil {
		fail(state.backupErrorText(err))
		return
	}
	if len(state.sessions) > 0 {
		fail(state.messages.Tools.BackupErrSessions)
		return
	}
	if refreshErr != nil {
		fail(state.backupErrorText(refreshErr))
		return
	}
	if state.syncScope.empty() {
		fail(state.messages.Tools.SyncErrNothingSelected)
		return
	}

	state.stopSyncTimer()
	if restamp {
		state.observeRemoteStamps(latest)
	}
	state.sync.holdBack = true
	_, err = state.applyBackupScopeRestamp(remote, state.syncScope, restamp)
	// What the restore itself asks of the sync engine (a saved password changed
	// by the vault is posted from the vault) is queued ahead of this.
	if !state.aiPost(func(state *State) { state.sync.holdBack = false }) {
		state.sync.holdBack = false
	}
	var partial *partialRestoreError
	switch {
	case errors.As(err, &partial):
		state.status = partial.message
		return
	case err != nil:
		state.status = state.backupErrorText(err)
		return
	}
	state.sync.etag, state.sync.last = tag, state.options.WallNow()
	state.sync.err, state.sync.retries = "", 0
	state.save()
	state.status = fmt.Sprintf(state.messages.Tools.BackupRestoredFmt, len(state.hosts))
}

// --- settings page -------------------------------------------------------

func (state *State) clickBackupSettings(id gfx.ID) bool {
	switch id {
	case hitBackupExport:
		state.openExportBackup()
	case hitBackupRestore:
		state.openRestoreBackup()
	case hitSyncConfigure:
		state.openSyncConfigure()
	case hitSyncConfigureS3:
		state.openS3Configure()
	case hitSyncConfigureGist:
		state.openGistConfigure()
	case hitSyncConfigureGitee:
		state.openGiteeConfigure()
	case hitSyncConfigureGitea:
		state.openGiteaConfigure()
	case hitSyncConfigureGitLab:
		state.openGitLabConfigure()
	case hitSyncConfigureCNB:
		state.openCNBConfigure()
	case hitSyncNow:
		if state.sync.configured() {
			state.syncNow()
		}
	case hitSyncRestore:
		state.openSyncRestore()
	case hitSyncAuto:
		if state.sync.configured() {
			state.sync.manual = !state.sync.manual
			state.sync.err, state.sync.retries, state.sync.runText = "", 0, ""
			if state.sync.manual {
				state.stopSyncTimer()
			}
			state.save()
			if !state.sync.manual {
				state.scheduleSync()
			}
		}
	default:
		if index, ok := id.In(hitSyncCategories); ok && index >= 0 && index < len(syncCategories) {
			state.toggleSyncCategory(syncCategories[index])
			return true
		}
		return false
	}
	return true
}

// toggleSyncCategory opens or closes one kind of content for this computer. The
// choice is local: closing never deletes anything here or on the server, and
// opening asks for a sync so that what was held back is exchanged soon.
func (state *State) toggleSyncCategory(category syncCategory) bool {
	return state.setSyncCategory(category, !state.syncScope.allows(category))
}

func (state *State) setSyncCategory(category syncCategory, wantAllowed bool) bool {
	// Settle queued async saves before snapshotting previous/base, because
	// draining a conflicting background save may refresh state.syncScope from
	// the store; wantAllowed already captured the direction the caller asked for.
	beforeBase := state.base()
	if beforeBase != nil {
		if _, opaque := beforeBase.opaque[syncExcludedKey]; opaque {
			state.status = fmt.Sprintf(state.messages.StatusSaveFailedFmt, configstore.ErrConflict)
			return false
		}
	}
	previous := state.syncScope
	if previous.allows(category) == wantAllowed {
		if wantAllowed {
			state.sync.err, state.sync.retries, state.sync.runText = "", 0, ""
			state.scheduleSync()
		}
		return true
	}
	state.syncScope = previous.toggled(category)
	if !state.saveResult() {
		// Conflict recovery may have already refreshed base and syncScope from
		// the store before failing to merge; only roll back when base is still
		// ours so in-memory syncScope stays aligned with the store.
		if state.base() == beforeBase {
			state.syncScope = previous
		}
		return false
	}
	if state.syncScope.allows(category) != wantAllowed {
		return false
	}
	if wantAllowed {
		state.sync.err, state.sync.retries, state.sync.runText = "", 0, ""
		state.scheduleSync()
	}
	return true
}

// syncTexts keeps the two descriptions of the cloud rows up to date; they are
// made again only when what they say changes (an empty text is made again).
func (state *State) syncTexts() (row, run string) {
	m, view := state.messages.Tools, &state.sync
	if view.textLanguage != state.language {
		view.rowText, view.runText, view.textLanguage = "", "", state.language
	}
	if view.rowText == "" {
		view.rowText = m.SyncRowNone
		if view.configured() {
			view.rowText = fmt.Sprintf(m.SyncRowFmt, view.location())
		}
	}
	if view.runText == "" || !view.runFor.Equal(view.last) {
		view.runFor = view.last
		if view.err != "" {
			view.runText = fmt.Sprintf(m.SyncRunFailedFmt, view.err)
		} else if view.last.IsZero() {
			view.runText = m.SyncRunNever
		} else {
			view.runText = fmt.Sprintf(m.SyncRunLastFmt, view.last.Local().Format("2006-01-02 15:04"))
		}
	}
	return view.rowText, view.runText
}

func (state *State) paintBackupSettings(page *settingsPage) {
	m := state.messages.Tools
	row, run := state.syncTexts()
	page.groups(func() {
		switch state.settingsSubTab() {
		case settingsTabBackupScope:
			page.group(m.SyncScopeGroup, func() {
				page.hintRow(m.SyncScopeDescription)
				for index, category := range syncCategories {
					label, description := state.syncCategoryText(category)
					page.toggleRow(label, description, state.syncScope.allows(category), hitSyncCategories.At(index))
				}
			})
			return
		case settingsTabBackupFile:
			page.group(m.BackupGroupFile, func() {
				page.actionRow(m.BackupExportRow, m.BackupExportDescription, false,
					components.ButtonAction{ID: hitBackupExport, Label: m.BackupExport, Variant: components.ButtonDefault},
					components.ButtonAction{ID: hitBackupRestore, Label: m.BackupRestore, Variant: components.ButtonDefault},
				)
			})
			return
		}
		page.group(m.BackupGroupSync, func() {
			// The services are seven buttons: in a narrow card they fold under one
			// another instead of leaving the card.
			page.actionRowFlow(m.SyncRow, row, false,
				components.ButtonAction{ID: hitSyncConfigure, Label: m.SyncConfigure, Variant: components.ButtonDefault},
				components.ButtonAction{ID: hitSyncConfigureS3, Label: m.SyncConfigureS3, Variant: components.ButtonDefault},
				components.ButtonAction{ID: hitSyncConfigureGist, Label: m.SyncConfigureGist, Variant: components.ButtonDefault},
				components.ButtonAction{ID: hitSyncConfigureGitee, Label: m.SyncConfigureGitee, Variant: components.ButtonDefault},
				components.ButtonAction{ID: hitSyncConfigureGitea, Label: m.SyncConfigureGitea, Variant: components.ButtonDefault},
				components.ButtonAction{ID: hitSyncConfigureGitLab, Label: m.SyncConfigureGitLab, Variant: components.ButtonDefault},
				components.ButtonAction{ID: hitSyncConfigureCNB, Label: m.SyncConfigureCNB, Variant: components.ButtonDefault},
			)
		})
		page.group(state.messages.SettingsSecSyncStatus, func() {
			// Automatic syncing is only configurable once a service is set up,
			// like Sync Now beside it; show the switch disabled until then.
			page.lineWith(m.SyncAuto, m.SyncAutoDescription, aiSwitchWidth, func() {
				page.switchSlot(hitSyncAuto, !state.sync.manual, !state.sync.configured(), m.SyncAuto)
			})
			page.actionRow(m.SyncRunRow, run, !state.sync.configured() || state.sync.working,
				components.ButtonAction{ID: hitSyncNow, Label: m.SyncNow, Variant: components.ButtonDefault},
				components.ButtonAction{ID: hitSyncRestore, Label: m.SyncRestore, Variant: components.ButtonDefault},
			)
		})
	})
}

// syncCategoryText is the settings page's words for one kind of content.
func (state *State) syncCategoryText(category syncCategory) (label, description string) {
	m := state.messages.Tools
	switch category {
	case syncCategoryHosts:
		return m.SyncScopeHosts, m.SyncScopeHostsDescription
	case syncCategorySettings:
		return m.SyncScopeSettings, m.SyncScopeSettingsDescription
	case syncCategoryOutboundProxy:
		return m.SyncScopeOutboundProxy, m.SyncScopeOutboundProxyDescription
	case syncCategoryNotes:
		return m.SyncScopeNotes, m.SyncScopeNotesDescription
	case syncCategorySnippets:
		return m.SyncScopeSnippets, ""
	case syncCategoryRoutes:
		return m.SyncScopeRoutes, ""
	case syncCategoryForwards:
		return m.SyncScopeForwards, ""
	case syncCategoryWorkspaces:
		return m.SyncScopeWorkspaces, m.SyncScopeWorkspacesDescription
	case syncCategoryCredentials:
		return m.SyncScopeCredentials, m.SyncScopeCredentialsDescription
	case syncCategoryKeys:
		return m.SyncScopeKeys, m.SyncScopeKeysDescription
	case syncCategoryAI:
		return m.SyncScopeAI, m.SyncScopeAIDescription
	case syncCategoryRules:
		return m.SyncScopeRules, m.SyncScopeRulesDescription
	case syncCategoryKnownHosts:
		return m.SyncScopeKnownHosts, m.SyncScopeKnownHostsDescription
	}
	return "", ""
}
