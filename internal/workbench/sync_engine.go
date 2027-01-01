package workbench

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"motty/internal/backup"
	"motty/internal/cloudsync"
	"motty/internal/configstore"
	"motty/internal/sshconn"
	"motty/internal/vault"
)

// Syncing. The server keeps one sealed file holding every shared record, every
// saved password and the trusted keys, each with the stamp of its version. A sync
// downloads it, takes in whatever is newer than what this computer has, and
// uploads the result if the server lacks something this computer knows. It never
// replaces the server's file with less than it held, so computers that sync in
// any order, and as often as they like, end up with the same data.

const (
	// syncAttempts is how often one sync starts over because another computer
	// replaced the file between its download and its upload.
	syncAttempts = 4
	// tombstoneKeep is how long a deletion is remembered, so that a computer
	// that was away for less than this still hears of it.
	tombstoneKeep = 90 * 24 * time.Hour
	// syncVersionTimeout bounds keeping the copy an upload replaces. It is
	// shorter than the sync timeout so a slow version write cannot consume the
	// time the real upload needs.
	syncVersionTimeout = 20 * time.Second
	// versionKeep is how many replaced backups the file stores keep unless the
	// user chose another count. Gist and repository history are not pruned by
	// the app.
	versionKeep    = 10
	minVersionKeep = 1
	maxVersionKeep = 100
)

// normalizeVersionKeep returns the count of replaced backups a service keeps:
// the stored count when it is inside the bounds the stepper allows, and the
// default otherwise (nothing stored, or a damaged state file).
func normalizeVersionKeep(value int) int {
	if value < minVersionKeep || value > maxVersionKeep {
		return versionKeep
	}
	return value
}

// syncKeepCount is how many replaced backups this installation keeps.
func (state *State) syncKeepCount() int { return normalizeVersionKeep(state.syncKeepVersions) }

// syncNow merges this computer's data with the server's. The network work is on
// a goroutine; what touches the window's data is on the window's thread.
func (state *State) syncNow() { state.runSync(false) }

// runSync starts a sync unless one is running. A quiet one, started by a change
// or at start, never opens a dialog and keeps the status line as it is.
func (state *State) runSync(quiet bool) {
	state.runSyncForEpoch(quiet, false, 0)
}

func (state *State) runSyncForEpoch(quiet, checkEpoch bool, epoch uint32) {
	if state.appAccessBlocked() {
		return
	}
	if state.sync.working {
		return
	}
	if err := state.refreshSyncScopeFromStore(); err != nil {
		if quiet {
			state.sync.err, state.sync.runText = err, ""
		} else {
			state.status = state.backupErrorText(err)
		}
		return
	}
	if !state.sync.configured() {
		return
	}
	if state.sync.staleCredentials {
		if quiet {
			state.sync.err, state.sync.runText = errSyncAccountChanged, ""
		} else {
			state.status = state.messages.Tools.SyncErrAccountChanged
		}
		return
	}
	if quiet && state.sync.manual {
		return
	}
	if checkEpoch && state.syncEpoch != epoch {
		return
	}
	if state.syncScope.empty() {
		if !quiet {
			state.status = state.messages.Tools.SyncErrNothingSelected
		}
		return
	}
	store, password, ok := state.syncLogin(func() { state.runSync(false) }, quiet)
	if !ok {
		return
	}
	state.sync.working, state.sync.err, state.sync.runText = true, nil, ""
	state.sync.retryTag = ""
	if !quiet {
		state.status = state.messages.Tools.SyncWorking
	}
	state.syncRound(store, password, 1)
}

func (state *State) cancelProfileSync() {
	if state.cancelSync != nil {
		state.cancelSync()
		state.cancelSync = nil
		state.syncGeneration++
		state.sync.working = false
	}
}

// syncRound downloads the server's file.
func (state *State) syncRound(store cloudsync.Store, password string, attempt int) {
	ctx, cancel := context.WithTimeout(context.Background(), syncTimeout)
	state.cancelSync = cancel
	generation := state.syncGeneration
	go func() {
		defer cancel()
		var remote backup.Document
		data, tag, err := store.Get(ctx)
		missing := errors.Is(err, cloudsync.ErrNotFound)
		switch {
		case missing:
			err, tag = nil, ""
		case err == nil:
			remote, err = backup.Open(data, password)
		}
		state.aiPost(func(state *State) {
			if generation == state.syncGeneration {
				state.syncMerge(store, password, attempt, generation, remote, tag, missing, data, err)
			}
		})
	}()
}

// errSyncServiceChanged reports that another session replaced or cleared the
// cloud sync account while a sync round was in progress.
var errSyncServiceChanged = errors.New("sync service changed")

// syncMerge takes the server's data in and, if the server lacks anything, sends
// the union back.
func (state *State) syncMerge(store cloudsync.Store, password string, attempt int, generation uint64, remote backup.Document, tag string, missing bool, previousData []byte, err error) {
	refreshErr := state.refreshSyncScopeFromStore()
	if generation != state.syncGeneration || state.sync.staleCredentials {
		return
	}
	if err != nil {
		state.syncFailed(err)
		return
	}
	if refreshErr != nil {
		state.syncFailed(refreshErr)
		return
	}
	epoch := state.syncEpoch
	upload, err := state.mergeRemote(remote, missing)
	if generation != state.syncGeneration || state.syncEpoch != epoch || state.sync.staleCredentials {
		return
	}
	if err != nil {
		state.syncFailed(err)
		return
	}
	refreshErr = state.refreshSyncScopeFromStore()
	if generation != state.syncGeneration || state.sync.staleCredentials {
		return
	}
	if refreshErr != nil {
		state.syncFailed(refreshErr)
		return
	}
	if upload == nil {
		state.syncDone(tag, "")
		return
	}
	// What the upload is conditioned on. A server that refuses a conditional
	// upload but keeps serving the same version cannot be told apart from a real
	// race by the refusal alone; re-reading the same version on a retry is what
	// tells them apart. Then the file goes back unconditionally, because holding
	// on to the condition would fail every upload after the first forever.
	previous := tag
	if state.sync.retryTag != "" && state.sync.retryTag == tag && tag != cloudsync.NoVersion {
		previous = cloudsync.NoVersion
	}
	// A version copy is named after when the backup it holds was made, so two
	// computers that keep the same copy name it the same.
	versionWhen := remote.Created
	if versionWhen.IsZero() {
		versionWhen = state.options.WallNow().UTC()
	}
	ctx, cancel := context.WithTimeout(context.Background(), syncTimeout)
	state.cancelSync = cancel
	keep := state.syncKeepCount()
	go func() {
		defer cancel()
		sealed, err := backup.Seal(*upload, password)
		if err == nil {
			archiveCtx, archiveCancel := context.WithTimeout(ctx, syncVersionTimeout)
			archivePrevious(archiveCtx, store, versionWhen, previousData)
			archiveCancel()
		}
		newTag := ""
		if err == nil {
			newTag, err = store.Put(ctx, sealed, previous)
		}
		if err == nil && newTag == "" {
			// The server did not say which version it stored; reading it back does.
			if _, read, readErr := store.Get(ctx); readErr == nil {
				newTag = read
			}
		}
		if err == nil {
			if pruner, ok := store.(cloudsync.VersionPruner); ok {
				pruneCtx, pruneCancel := context.WithTimeout(ctx, syncVersionTimeout)
				_ = pruner.PruneVersions(pruneCtx, keep)
				pruneCancel()
			}
		}
		created := ""
		if holder, ok := store.(gistHolder); ok {
			created = holder.ID() // a first upload makes the gist; remember where
		}
		state.aiPost(func(state *State) {
			refreshErr := state.refreshSyncAccountFromStore()
			if generation != state.syncGeneration || state.sync.staleCredentials {
				return
			}
			if refreshErr != nil {
				// Keep a newly created Gist ID out-of-band (without mutating
				// gist.id or writing to a failing store) so reloads of the same
				// target keep it and retries update that gist instead of creating
				// a duplicate, while a real target switch discards it.
				if err == nil && state.sync.kind == syncGist && created != "" && state.sync.gist.id == "" {
					state.sync.pendingGistID = created
				}
				state.syncFailed(refreshErr)
				return
			}
			switch {
			case errors.Is(err, cloudsync.ErrChanged) && attempt < syncAttempts:
				if tag != "" && tag != cloudsync.NoVersion {
					state.sync.retryTag = tag
				}
				state.syncRound(store, password, attempt+1)
			case err != nil:
				state.syncFailed(err)
			default:
				state.syncDone(newTag, created)
			}
		})
	}()
}

func (state *State) syncDone(tag, created string) {
	state.sync.working, state.sync.err, state.sync.retries = false, nil, 0
	state.sync.etag, state.sync.last = tag, state.options.WallNow()
	state.sync.retryTag = ""
	state.sync.runText = ""
	if created == "" && state.sync.kind == syncGist && state.sync.gist.id == "" && state.sync.pendingGistID != "" {
		created = state.sync.pendingGistID
	}
	if state.sync.kind == syncGist && created != "" && created != state.sync.gist.id {
		previous := state.sync
		state.sync.gist.id, state.sync.pendingGistID, state.sync.rowText = created, "", ""
		if err := state.saveWithResult(); err != nil {
			if state.sync.gist.id == created || state.sync.gist.id == previous.gist.id {
				sameWithoutGistID := state.sync
				sameWithoutGistID.gist.id = previous.gist.id
				if sameWithoutGistID.sameRevision(previous) {
					state.sync.gist.id = previous.gist.id
					if previous.gist.id == "" {
						state.sync.pendingGistID = created
					}
					state.sync.rowText = ""
					if !state.sync.staleCredentials && !state.sync.manual && syncRetryable(err) {
						state.sync.retries++
						state.armSyncTimer(min(state.syncRetryBase<<(state.sync.retries-1), syncRetryMax))
					}
				}
			}
			return
		}
		if state.options.Group != nil {
			state.options.Group.syncAccountSaved(state)
		}
	} else {
		state.sync.pendingGistID = ""
		state.save()
	}
	state.status = state.messages.Tools.SyncDone
	if state.sync.again {
		state.sync.again = false
		state.scheduleSync()
	}
}

// mergeRemote takes the server's data into this computer. It returns the
// document to upload, or nil when the server already holds everything here.
func (state *State) mergeRemote(remote backup.Document, missing bool) (*backup.Document, error) {
	if state.appAccessBlocked() {
		return nil, errAppLocked
	}
	if !state.hasStore() {
		return nil, errSyncNoStore
	}
	if remote.Format > configFormat {
		return nil, backup.ErrTooNew
	}
	beforeGen := state.syncGeneration
	if err := state.refreshSyncScopeFromStore(); err != nil {
		return nil, err
	}
	if state.syncGeneration != beforeGen || state.sync.staleCredentials {
		return nil, errSyncServiceChanged
	}
	opened := state.secrets.vault
	// The selection is a snapshot of this round: changing it on the settings page
	// while the file is on its way must not make half of a round follow one rule
	// and half the other.
	scope := state.syncScope

	// Passwords saved before they were versioned get a stamp now, so that they are
	// compared with the server's by when they were last changed here and not
	// lost to any stamped copy.
	if opened != nil {
		if _, err := opened.Export(); err != nil {
			return nil, err
		}
		if err := state.refreshSyncScopeFromStore(); err != nil {
			return nil, err
		}
		if state.syncGeneration != beforeGen || state.sync.staleCredentials {
			return nil, errSyncServiceChanged
		}
	}
	var received []vault.Secret
	var stamps []configstore.Stamp
	for _, secret := range remote.Secrets {
		if excludedFromBackup(secret.Name) {
			continue
		}
		// The clock must outrank every version seen, including one this computer
		// chooses not to take: an edit made here later must still be the later one.
		stamps = append(stamps, configstore.Stamp(secret.Stamp))
		if !scope.allowsSecret(secret.Name) || !state.store().Acceptable(configstore.Stamp(secret.Stamp)) {
			continue
		}
		received = append(received, secret)
	}
	// The same for the records of a closed category: they are not merged, but
	// their versions are seen and the next edit here must outrank them.
	for _, record := range remote.Records {
		if record.Kind == kindDeviceSetting {
			continue
		}
		if !scope.allowsRecord(record.Kind) {
			stamps = append(stamps, record.Stamp)
		}
	}
	keysChanged, storedKeysChanged := false, false
	if opened != nil && len(received) > 0 {
		applied, err := opened.Merge(received)
		if err != nil {
			return nil, err
		}
		for _, secret := range applied {
			keysChanged = keysChanged || strings.HasPrefix(secret.Name, aiKeySecretName(""))
			storedKeysChanged = storedKeysChanged || sshconn.IsStoredKey(secret.Name)
		}
	}
	if err := state.store().Observe(stamps...); err != nil {
		return nil, err
	}

	holdable, _ := holdableRecords(remote.Records)
	holdable = scope.filterRecords(holdable)
	if err := state.flushNotesForSync(); err != nil {
		return nil, err
	}
	notesChanged := false
	if scope.allows(syncCategoryNotes) {
		// A conflict copy is a write on this computer; a closed notes category must
		// not take the server's bodies in through the back door.
		var err error
		notesChanged, err = state.preserveNoteConflicts(holdable)
		if err != nil {
			return nil, err
		}
	}
	result, err := state.store().Merge(holdable)
	if err != nil {
		return nil, err
	}
	if len(result.Applied) > 0 || notesChanged {
		if err := state.reloadShared(); err != nil {
			return nil, err
		}
		state.reloadOtherWindows()
	}
	if storedKeysChanged {
		state.reloadStoredIdentities()
	}
	if keysChanged && state.ai.store != nil {
		// A key was changed on another computer: the providers keep it in memory.
		state.pauseSave++
		state.reloadAI()
		state.pauseSave--
	}
	if scope.allowsKnownHosts() {
		if err := state.mergeKnownHosts(remote.KnownHosts); err != nil {
			return nil, err
		}
	}
	if err := state.pruneTombstones(); err != nil {
		return nil, err
	}

	// What goes back is the union of the two, so nothing the server holds is lost
	// to a computer that could not read it (a locked vault, a newer build). The
	// server's records of a closed category are part of that: this computer does
	// not send its own, but it must not delete the other computers' copies either.
	records, err := state.store().Records()
	if err != nil {
		return nil, err
	}
	records = scope.filterRecords(records)
	records = append(records, passedOn(records, remote.Records, holdable)...)
	local := backup.Document{Created: state.options.WallNow().UTC(), Device: state.store().Device(), Format: configFormat, Writer: configWriter(), Records: records}
	if scope.allowsKnownHosts() {
		localHosts := ""
		if data, err := os.ReadFile(state.options.KnownHostsPath); err == nil {
			localHosts = string(data)
		}
		local.KnownHosts = unionLines(remote.KnownHosts, localHosts)
	} else {
		// Not ours to change: what the server holds goes back exactly as it came.
		local.KnownHosts = remote.KnownHosts
	}
	if opened != nil {
		exported, err := opened.Export()
		if err != nil {
			return nil, err
		}
		for _, secret := range exported {
			if !excludedFromBackup(secret.Name) && scope.allowsSecret(secret.Name) {
				local.Secrets = append(local.Secrets, secret)
			}
		}
	}
	if err := state.refreshSyncScopeFromStore(); err != nil {
		return nil, err
	}
	if state.syncGeneration != beforeGen || state.sync.staleCredentials {
		return nil, errSyncServiceChanged
	}
	local.Secrets = unionSecrets(local.Secrets, received)
	for _, secret := range remote.Secrets {
		if excludedFromBackup(secret.Name) || scope.allowsSecret(secret.Name) {
			continue
		}
		local.Secrets = append(local.Secrets, secret)
	}
	sortSecrets(local.Secrets)

	newer, err := state.store().Newer(remote.Records)
	if err != nil {
		return nil, err
	}
	newer = scope.filterRecords(newer)
	secretsChanged := secretsNewer(scope.filterSecrets(local.Secrets), scope.filterSecrets(remote.Secrets))
	hostsChanged := scope.allowsKnownHosts() && hasNewLines(local.KnownHosts, remote.KnownHosts)
	if !missing && len(newer) == 0 && !secretsChanged && !hostsChanged {
		return nil, nil
	}
	return &local, nil
}

// pruneTombstones drops the deletions older than tombstoneKeep from the saved
// passwords and from the shared records. A device away for less than that still
// hears of them; one away for longer was going to resurrect them anyway. Sync
// prunes on every merge, and starting prunes too, so a computer that never syncs
// does not carry deletions forever: in the vault they would fill the file.
func (state *State) pruneTombstones() error {
	if _, err := state.store().Prune(tombstoneKeep); err != nil {
		return err
	}
	if state.secrets.vault == nil || !state.secrets.vault.KeyLoaded() {
		return nil
	}
	cutoff := string(configstore.CutoffStamp(state.options.WallNow().Add(-tombstoneKeep)))
	_, err := state.secrets.vault.Prune(cutoff)
	return err
}

// passedOn are the server's records that this computer would not hold because it
// cannot read them (a newer build wrote them): they go back as they are, so an
// older build never strips what a newer one put on the server.
func passedOn(local, remote, holdable []configstore.Record) []configstore.Record {
	held := make(map[configstore.Key]bool, len(holdable))
	for _, record := range holdable {
		held[configstore.Key{Kind: record.Kind, ID: record.ID}] = true
	}
	have := make(map[configstore.Key]bool, len(local))
	for _, record := range local {
		have[configstore.Key{Kind: record.Kind, ID: record.ID}] = true
	}
	var passed []configstore.Record
	for _, record := range remote {
		if record.Kind == kindDeviceSetting {
			continue
		}
		key := configstore.Key{Kind: record.Kind, ID: record.ID}
		if !held[key] && !have[key] {
			passed = append(passed, record)
		}
	}
	return passed
}

// unionLines is remote's lines followed by the lines of local it lacks.
func unionLines(remote, local string) string {
	have := map[string]bool{}
	var lines []string
	for _, text := range []string{remote, local} {
		for _, line := range strings.Split(text, "\n") {
			if line = strings.TrimSpace(line); line != "" && !have[line] {
				have[line] = true
				lines = append(lines, line)
			}
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

// reloadShared brings the window's shared data up to date with the store, after
// records came in from another computer. What is open keeps running.
func (state *State) reloadShared() error {
	if err := state.refreshShared(); err != nil {
		return err
	}
	state.save() // what was here and never recorded (a provider of the assistant, say)
	return nil
}

// refreshShared replaces the shared data with the store's without writing back.
func (state *State) refreshShared() error {
	entries, _, err := state.store().Load()
	if err != nil {
		return err
	}
	return state.applySharedEntries(entries, true)
}

func (state *State) applySharedEntries(entries []configstore.Entry, replaceBase bool) error {
	development := append([]byte(nil), state.base().development...)
	saved, base, err := joinState(entries, state.base().local)
	if err != nil {
		return err
	}
	if replaceBase {
		base.development = development
		// This window's own value is nobody else's to rewrite: it is carried over so
		// the next save patches its own record rather than emptying it.
		base.windowName, base.window = state.base().windowName, state.base().window
	}
	if saved.AIProviders == nil && state.recordedProviders(kindAIProvider) > 0 {
		saved.AIProviders = &[]savedAIProvider{} // all it had recorded are gone
	}
	if saved.AICLIProviders == nil && state.recordedProviders(kindAICLIProvider) > 0 {
		saved.AICLIProviders = &[]savedAIProvider{}
	}
	prevBase := state.base()
	prevSync, hadPrevSync := prevBase.payloads[syncConfigKey]
	_, hadPrevOpaqueSync := prevBase.opaque[syncConfigKey]
	nextSync, hasNextSync := base.payloads[syncConfigKey]
	_, hasNextOpaqueSync := base.opaque[syncConfigKey]
	syncChanged := hadPrevOpaqueSync != hasNextOpaqueSync || hadPrevSync != hasNextSync || !bytes.Equal(prevSync, nextSync)
	if replaceBase {
		state.setBase(base)
	}
	state.restoreSyncScope(saved)
	if syncChanged || !replaceBase {
		state.restoreSync(saved.Sync)
	}
	state.restoreShared(saved)
	state.forgetSaved()
	state.hostDataChanged()
	state.rebuildTabOptions()
	return nil
}

// unionSecrets is every secret of both lists, the later version of each name.
func unionSecrets(local, other []vault.Secret) []vault.Secret {
	byName := make(map[string]vault.Secret, len(local)+len(other))
	for _, list := range [][]vault.Secret{other, local} {
		for _, secret := range list {
			if known, ok := byName[secret.Name]; !ok || known.Stamp < secret.Stamp {
				byName[secret.Name] = secret
			}
		}
	}
	union := make([]vault.Secret, 0, len(byName))
	for _, secret := range byName {
		union = append(union, secret)
	}
	sortSecrets(union)
	return union
}

// sortSecrets puts saved passwords in the name order the backup file uses, so
// that merging lists with different origins still writes the same file.
func sortSecrets(secrets []vault.Secret) {
	slices.SortFunc(secrets, func(left, right vault.Secret) int { return strings.Compare(left.Name, right.Name) })
}

// secretsNewer says whether local holds a secret that remote lacks or has an
// older version of.
func secretsNewer(local, remote []vault.Secret) bool {
	have := make(map[string]string, len(remote))
	for _, secret := range remote {
		have[secret.Name] = secret.Stamp
	}
	for _, secret := range local {
		if stamp, ok := have[secret.Name]; !ok || stamp < secret.Stamp {
			return true
		}
	}
	return false
}

// hasNewLines says whether local has a line that remote lacks.
func hasNewLines(local, remote string) bool {
	have := map[string]bool{}
	for _, line := range strings.Split(remote, "\n") {
		have[strings.TrimSpace(line)] = true
	}
	for _, line := range strings.Split(local, "\n") {
		if line = strings.TrimSpace(line); line != "" && !have[line] {
			return true
		}
	}
	return false
}

// archivePrevious keeps the copy a sync replaces before it is overwritten. A
// service that refuses a second file still syncs as before: the history is a
// convenience, not something to fail a sync over.
func archivePrevious(ctx context.Context, store cloudsync.Store, when time.Time, data []byte) {
	if len(data) == 0 {
		return
	}
	if versioned, ok := store.(cloudsync.VersionedStore); ok {
		_ = versioned.PutVersion(ctx, when, data)
	}
}
