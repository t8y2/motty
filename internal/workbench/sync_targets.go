package workbench

import (
	"bytes"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"

	"motty/internal/backup"
	"motty/internal/configstore"
	"motty/internal/vault"
)

const syncTargetSecretPrefix = "sync-target:"

var syncConfigKey = configstore.Key{Kind: kindDeviceSetting, ID: "sync"}

func (view syncState) targetSecretName(name string) string {
	if view.id == "" || name == "" {
		return name
	}
	return syncTargetSecretPrefix + view.id + ":" + name
}

func (view syncState) backupSecretName() string {
	return view.targetSecretName(backupPasswordSecret)
}

func (view syncState) credentialSecretName() string {
	return view.targetSecretName(syncCredentialIDSecret)
}

// sameLogin prevents a blank credential field from forwarding a saved login
// to a different server or account. The backup password is never sent there.
func (view syncState) sameLogin(next syncState) bool {
	if view.kind != next.kind {
		return false
	}
	switch view.kind {
	case syncS3:
		return view.s3.endpoint == next.s3.endpoint && view.s3.accessKey == next.s3.accessKey
	case syncGist:
		return view.gist.provider == next.gist.provider && view.gist.api == next.gist.api && view.gist.cli == next.gist.cli
	case syncRepofile:
		return view.repofile.provider == next.repofile.provider && view.repofile.server == next.repofile.server
	default:
		return view.url == next.url && view.user == next.user
	}
}

func (view syncState) sameTarget(next syncState) bool {
	return view.sameLogin(next) && view.allowInsecureHTTP == next.allowInsecureHTTP &&
		view.path == next.path && view.s3 == next.s3 &&
		view.gist == next.gist && view.repofile == next.repofile
}

func (view syncState) sameRevision(next syncState) bool {
	return view.id == next.id && view.revision == next.revision && view.credentialID == next.credentialID && view.sameTarget(next)
}

func (state *State) restoreSync(saved *savedSync) {
	state.syncInactive = nil
	if saved != nil {
		for index := range saved.Inactive {
			target := saved.Inactive[index].target()
			if target.configured() {
				state.syncInactive = append(state.syncInactive, target)
			}
		}
	}
	work := state.sync
	next := saved.target()
	if state.restoring {
		if state.options.Group != nil && state.options.Group.observeVaultSyncOnRestore(state.secrets.vault, next) && next.configured() {
			next.staleCredentials = true
		}
		state.sync = next
		return
	}
	if work.sameRevision(next) {
		// Normal reloads bring in persisted progress and the auto-sync preference
		// without disturbing this window's timer, request, or retry state.
		state.sync.etag, state.sync.last, state.sync.manual = next.etag, next.last, next.manual
		if next.gist.id != "" {
			state.sync.pendingGistID = ""
		}
		if next.manual {
			state.stopSyncTimer()
		}
		return
	}
	wasConfigured := work.configured()
	state.replaceSyncTarget(next)
	if wasConfigured || next.configured() {
		if state.options.Group != nil {
			state.options.Group.markVaultSyncStale(state.secrets.vault)
		}
		if next.configured() {
			state.sync.staleCredentials = true
		}
	}
}

func (state *State) savedSyncValue() *savedSync {
	if !state.sync.configured() && len(state.syncInactive) == 0 && !state.sync.manual {
		return nil
	}
	saved := state.sync.savedTarget()
	for _, target := range state.syncInactive {
		saved.Inactive = append(saved.Inactive, target.savedTarget())
	}
	return &saved
}

func (state *State) replaceSyncTarget(next syncState) {
	state.stopSyncTimer()
	state.cancelProfileSync()
	if state.status == state.messages.Tools.SyncWorking || state.status == state.messages.Tools.SyncRestoreVersions {
		state.status = ""
	}
	state.syncEpoch++
	state.syncGeneration++
	state.sync = next
}

func (state *State) inactiveSyncIndex(id string) int {
	return slices.IndexFunc(state.syncInactive, func(target syncState) bool { return target.id == id })
}

// A form opened before another window edited or removed this target must
// never recreate it or overwrite newer credentials.
func (state *State) syncTargetIsCurrent(draft syncState) bool {
	if !draft.configured() {
		return true
	}
	if state.sync.configured() && state.sync.id == draft.id {
		return state.sync.sameRevision(draft)
	}
	index := state.inactiveSyncIndex(draft.id)
	return index >= 0 && state.syncInactive[index].sameRevision(draft)
}

func (state *State) checkSyncSecretFor(target syncState, name string) (found, mismatch bool) {
	opened := state.secrets.vault
	if opened == nil || name == "" {
		return false, false
	}
	_, ok, err := opened.Get(name)
	if err != nil || !ok {
		return false, false
	}
	matched, err := state.syncCredentialsMatchVaultFor(opened, target)
	if err != nil {
		return false, false
	}
	if !matched {
		if state.sync.configured() && state.sync.id == target.id {
			state.sync.staleCredentials = true
			if state.options.Group != nil {
				state.options.Group.markVaultSyncStale(opened)
			}
		}
		return false, true
	}
	return true, false
}

func (state *State) saveSyncTarget(draft, target syncState, secret, password string) string {
	m := state.messages.Tools
	if password != "" && len(password) < backup.MinPasswordLength {
		return m.BackupErrPasswordShort
	}
	if err := state.refreshSyncScopeFromStore(); err != nil {
		return state.backupErrorText(err)
	}
	if !state.syncTargetIsCurrent(draft) {
		return m.SyncTargetChanged
	}
	editing := draft.configured()
	editingActive := editing && state.sync.configured() && state.sync.id == draft.id
	if editing {
		target.id, target.revision = draft.id, draft.revision+1
	} else {
		target.id = uuid.NewString()
	}
	if target.secretName() != "" && secret == "" {
		if !editing || !draft.sameLogin(target) {
			return target.fieldsError(m)
		}
		if editingActive && state.sync.staleCredentials {
			return m.SyncErrAccountChanged
		}
		found, mismatch := state.checkSyncSecretFor(draft, draft.secretName())
		if !found {
			if mismatch {
				return m.SyncErrAccountChanged
			}
			return target.fieldsError(m)
		}
	}
	if password == "" {
		if !editing {
			return target.fieldsError(m)
		}
		if editingActive && state.sync.staleCredentials {
			return m.SyncErrAccountChanged
		}
		found, mismatch := state.checkSyncSecretFor(draft, draft.backupSecretName())
		if !found {
			if mismatch {
				return m.SyncErrAccountChanged
			}
			return target.fieldsError(m)
		}
	}

	credID, idErr := newSyncCredentialID()
	if idErr != nil {
		return fmt.Sprintf(state.messages.VaultSaveFailedFmt, state.vaultErrorText(idErr))
	}
	target.credentialID = credID

	var changes []vault.Change
	if secret != "" {
		changes = append(changes, vault.Change{Name: target.secretName(), Value: secret})
	}
	if password != "" {
		changes = append(changes, vault.Change{Name: target.backupSecretName(), Value: password})
	}
	if old := draft.secretName(); editing && old != "" && old != target.secretName() {
		changes = append(changes, vault.Change{Name: old, Delete: true})
	}
	changes = append(changes, vault.Change{Name: target.credentialSecretName(), Value: credID})

	next, inactive := state.sync, state.syncInactive
	switch {
	case editing && next.configured() && next.id == draft.id:
		if next.sameTarget(target) && password == "" {
			target.etag, target.last = next.etag, next.last
		}
		next = target
	case editing:
		index := state.inactiveSyncIndex(draft.id)
		if inactive[index].sameTarget(target) && password == "" {
			target.etag, target.last = inactive[index].etag, inactive[index].last
		}
		inactive = slices.Clone(inactive)
		inactive[index] = target
	case !next.configured() && len(inactive) == 0:
		next = target
	default:
		inactive = append(slices.Clone(inactive), target)
	}
	if err := state.commitSyncTargets(next, inactive, changes); err != nil {
		return err.Error()
	}
	if state.sync.id == target.id && state.sync.configured() {
		state.testSync()
	}
	return ""
}

// Commit the installation's target list and its vault changes together.
// Window reloads can read the vault, so notify them after releasing its lock.
func (state *State) commitSyncTargets(next syncState, inactive []syncState, changes []vault.Change) error {
	m := state.messages.Tools
	switch {
	case state.appAccessBlocked():
		return errors.New(state.backupErrorText(errAppLocked))
	case state.saveBlocked:
		if state.modal == modalNone {
			state.modal = modalStateNotice
		}
		return fmt.Errorf(state.messages.StatusSaveFailedFmt, errors.New("configuration was written by a newer build"))
	case !state.hasStore() || state.pauseSave > 0:
		return errors.New(m.SyncErrNoStore)
	}
	if len(changes) > 0 && state.secrets.vault == nil {
		return errors.New(m.SyncErrNeedsVault)
	}

	attempt := func() (previous syncState, wasStale bool, saved savedState, commitErr, err error) {
		state.settleSaves()
		previous, previousInactive, saved := state.sync, state.syncInactive, *state.lastSaved()
		wasStale = previous.staleCredentials
		nextCopy := next
		nextCopy.manual = previous.manual
		commit := func() error {
			state.sync, state.syncInactive = nextCopy, inactive
			if saveErr := state.saveWithResultWithoutRefresh(); saveErr != nil {
				state.sync, state.syncInactive = previous, previousInactive
				commitErr = saveErr
				return saveErr
			}
			return nil
		}
		if len(changes) == 0 {
			err = commit()
		} else {
			err = state.secrets.vault.ApplyWithCommit(changes, commit)
		}
		if err != nil {
			state.sync, state.syncInactive = previous, previousInactive
		}
		return previous, wasStale, saved, commitErr, err
	}

	beforeBaseSync := append([]byte(nil), state.base().payloads[syncConfigKey]...)
	_, beforeHadBaseSync := state.base().payloads[syncConfigKey]
	_, beforeOpaqueSync := state.base().opaque[syncConfigKey]

	previous, wasStale, saved, commitErr, err := attempt()
	var refreshErr error
	if errors.Is(commitErr, configstore.ErrConflict) && !errors.Is(err, vault.ErrConflict) && !errors.Is(err, vault.ErrRollbackFailed) {
		refreshErr = state.refreshShared()
		if refreshErr == nil {
			afterBaseSync, afterHadBaseSync := state.base().payloads[syncConfigKey]
			_, afterOpaqueSync := state.base().opaque[syncConfigKey]
			syncRecordChanged := afterOpaqueSync != beforeOpaqueSync || afterHadBaseSync != beforeHadBaseSync || !bytes.Equal(afterBaseSync, beforeBaseSync)
			if !syncRecordChanged {
				previous, wasStale, saved, commitErr, err = attempt()
				if errors.Is(commitErr, configstore.ErrConflict) {
					refreshErr = state.refreshShared()
				}
			}
		}
	}
	if err != nil {
		if errors.Is(err, vault.ErrConflict) || errors.Is(err, vault.ErrRollbackFailed) {
			_ = state.refreshShared()
			if errors.Is(err, vault.ErrRollbackFailed) && state.sync.configured() {
				state.sync.staleCredentials = true
				if state.options.Group != nil {
					state.options.Group.markVaultSyncStale(state.secrets.vault)
				}
			}
			if state.sync.staleCredentials {
				return errors.New(m.SyncErrAccountChanged)
			}
		}
		if errors.Is(err, vault.ErrNeedsConversion) {
			return errors.New(m.BackupErrVault)
		}
		if commitErr != nil && !errors.Is(err, vault.ErrConflict) && !errors.Is(err, vault.ErrRollbackFailed) {
			err = errors.Join(commitErr, refreshErr)
		}
		return fmt.Errorf(state.messages.StatusSaveFailedFmt, state.vaultErrorText(err))
	}
	if !previous.sameRevision(state.sync) {
		updated := state.sync
		state.sync = previous
		state.replaceSyncTarget(updated)
	}
	fields := changedSavedFields(saved, *state.lastSaved())
	state.configurationSaved(fields, false, false)
	if state.options.Group != nil && !state.sync.staleCredentials && (!wasStale || len(changes) > 0) {
		state.options.Group.syncAccountSaved(state)
	}
	state.sshSyncFlush()
	return nil
}

func (state *State) activateSyncTarget(index int) {
	if index < 0 || index >= len(state.syncInactive) {
		return
	}
	target := state.syncInactive[index]
	if err := state.refreshSyncScopeFromStore(); err != nil {
		state.status = state.backupErrorText(err)
		return
	}
	if state.sync.staleCredentials {
		state.status = state.messages.Tools.SyncErrAccountChanged
		return
	}
	currentIndex := state.inactiveSyncIndex(target.id)
	if currentIndex < 0 || !state.syncInactive[currentIndex].sameRevision(target) {
		state.status = state.messages.Tools.SyncTargetChanged
		return
	}
	target = state.syncInactive[currentIndex]
	if opened := state.secrets.vault; opened != nil && opened.KeyLoaded() {
		matched, err := state.syncCredentialsMatchVaultFor(opened, target)
		if err != nil {
			state.status = state.vaultErrorText(err)
			return
		}
		if !matched {
			state.status = state.messages.Tools.SyncErrAccountChanged
			return
		}
	}
	inactive := slices.Delete(slices.Clone(state.syncInactive), currentIndex, currentIndex+1)
	if state.sync.configured() {
		saved := state.sync.savedTarget()
		inactive = append(inactive, saved.target())
	}
	if err := state.commitSyncTargets(target, inactive, nil); err != nil {
		state.status = err.Error()
		return
	}
	state.testSync()
}

func (state *State) stopCloudSync() {
	before := state.sync
	if !before.configured() {
		return
	}
	if err := state.refreshSyncScopeFromStore(); err != nil {
		state.status = state.backupErrorText(err)
		return
	}
	if !state.sync.sameRevision(before) {
		state.status = state.messages.Tools.SyncTargetChanged
		return
	}
	saved := state.sync.savedTarget()
	inactive := append(slices.Clone(state.syncInactive), saved.target())
	if err := state.commitSyncTargets(syncState{}, inactive, nil); err != nil {
		state.status = err.Error()
	} else {
		state.status = ""
	}
}

func (state *State) markSavedSyncSecrets(form *formDialog, target syncState, login, password int) {
	if !target.configured() {
		return
	}
	hint := state.messages.FieldPasswordKeepHint
	if target.secretName() != "" {
		form.fields[login].placeholder = hint
	}
	form.fields[password].placeholder = hint
}

func (state *State) openSyncTarget(target syncState) {
	switch target.kind {
	case syncS3:
		state.openS3Configure(target)
	case syncGist:
		state.openSnippetConfigure(target.gist.provider, target)
	case syncRepofile:
		state.openRepositoryConfigure(target.repofile.provider, target)
	default:
		state.openSyncConfigure(target)
	}
}

func (state *State) confirmRemoveSyncTarget(target syncState) {
	m := state.messages.Tools
	state.openForm(formDialog{
		title: m.SyncRemoveServer, description: fmt.Sprintf(m.SyncRemoveServerFmt, target.location()),
		submit: m.SyncRemove, danger: true, initial: hitFormCancel,
		run: func(state *State, _ *formDialog) string {
			if err := state.refreshSyncScopeFromStore(); err != nil {
				return state.backupErrorText(err)
			}
			index := state.inactiveSyncIndex(target.id)
			if index < 0 || !state.syncInactive[index].sameRevision(target) {
				return m.SyncTargetChanged
			}
			changes := []vault.Change{
				{Name: target.backupSecretName(), Delete: true},
				{Name: target.credentialSecretName(), Delete: true},
			}
			if name := target.secretName(); name != "" {
				changes = append(changes, vault.Change{Name: name, Delete: true})
			}
			inactive := slices.Delete(slices.Clone(state.syncInactive), index, index+1)
			if err := state.commitSyncTargets(state.sync, inactive, changes); err != nil {
				return err.Error()
			}
			return ""
		},
	})
}

var (
	hitSyncEditActive = tree.ID(backupUiHits, "edit-active-server")
	hitSyncStop       = tree.ID(backupUiHits, "stop-cloud-sync")
)

func syncTargetAction(action, targetID string) gfx.ID {
	return tree.ID(backupUiHits, action+"-"+targetID)
}

func (state *State) clickSyncTarget(id gfx.ID) bool {
	switch id {
	case hitSyncEditActive:
		if state.sync.configured() {
			state.openSyncTarget(state.sync)
		}
		return true
	case hitSyncStop:
		if state.sync.configured() {
			state.stopCloudSync()
		}
		return true
	}
	for index, target := range state.syncInactive {
		switch id {
		case syncTargetAction("edit", target.id):
			state.openSyncTarget(target)
		case syncTargetAction("use", target.id):
			state.activateSyncTarget(index)
		case syncTargetAction("remove", target.id):
			state.confirmRemoveSyncTarget(target)
		default:
			continue
		}
		return true
	}
	return false
}

func (state *State) paintSyncTargets(page *settingsPage, activeLocation string) {
	m := state.messages.Tools
	if state.sync.configured() {
		page.actionRowFlow(m.SyncRow, activeLocation, false,
			components.ButtonAction{ID: hitSyncEditActive, Label: m.SyncEdit},
			components.ButtonAction{ID: hitSyncStop, Label: m.SyncStop},
		)
	} else {
		page.hintRow(m.SyncRowNone)
	}
	for _, target := range state.syncInactive {
		page.actionRowFlow(target.location(), "", false,
			components.ButtonAction{ID: syncTargetAction("use", target.id), Label: m.SyncUseServer},
			components.ButtonAction{ID: syncTargetAction("edit", target.id), Label: m.SyncEdit},
			components.ButtonAction{ID: syncTargetAction("remove", target.id), Label: m.SyncRemove},
		)
	}
}
