package workbench

import (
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
	case syncSFTP:
		return view.sftp.hostID == next.sftp.hostID && view.sftp.port == next.sftp.port
	default:
		return view.url == next.url && view.user == next.user
	}
}

func (view syncState) sameTarget(next syncState) bool {
	return view.sameLogin(next) && view.allowInsecureHTTP == next.allowInsecureHTTP &&
		view.path == next.path && view.s3 == next.s3 &&
		view.gist == next.gist && view.repofile == next.repofile &&
		view.sftp == next.sftp
}

func (view syncState) sameRevision(next syncState) bool {
	return view.id == next.id && view.revision == next.revision && view.sameTarget(next)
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
	next := saved.target()
	if !state.sync.sameRevision(next) {
		state.replaceSyncTarget(next)
		return
	}
	// Normal reloads bring in persisted progress and the auto-sync preference
	// without disturbing this window's timer, request, or retry state.
	state.sync.etag, state.sync.last, state.sync.manual = next.etag, next.last, next.manual
	if next.manual {
		state.stopSyncTimer()
		state.stopSFTPPoll()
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
	wasAllAgentHosts := state.effectiveAgentHostMode() == agentHostModeAll
	state.stopSyncTimer()
	state.stopSFTPPoll()
	state.closeSFTPLiveStore()
	state.cancelProfileSync()
	if state.status == state.messages.Tools.SyncWorking || state.status == state.messages.Tools.SyncRestoreVersions {
		state.status = ""
	}
	state.syncEpoch++
	next.working = false
	state.sync = next
	if wasAllAgentHosts {
		state.setAgentHostMode(agentHostModeAll)
		state.syncWebAgentHosts()
	}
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

func (state *State) saveSyncTarget(draft, target syncState, secret, password string) string {
	m := state.messages.Tools
	if !state.syncTargetIsCurrent(draft) {
		return m.SyncTargetChanged
	}
	editing := draft.configured()
	if editing {
		target.id, target.revision = draft.id, draft.revision+1
	} else {
		target.id = uuid.NewString()
	}
	if target.secretName() != "" && secret == "" &&
		(!editing || !draft.sameLogin(target) || !state.hasSyncSecret(draft.secretName())) {
		return target.fieldsError(m)
	}
	if password == "" && (!editing || !state.hasSyncSecret(draft.backupSecretName())) {
		return target.fieldsError(m)
	}
	if password != "" && len(password) < backup.MinPasswordLength {
		return m.BackupErrPasswordShort
	}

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
	previous, previousInactive, saved := state.sync, state.syncInactive, *state.lastSaved()
	next.manual = previous.manual
	state.sync, state.syncInactive = next, inactive
	var err error
	if len(changes) == 0 {
		err = state.saveWithResultWithoutRefresh()
	} else if state.secrets.vault == nil {
		err = errors.New(state.messages.Tools.SyncErrNeedsVault)
	} else {
		err = state.secrets.vault.ApplyWithCommit(changes, state.saveWithResultWithoutRefresh)
	}
	if err != nil {
		state.sync, state.syncInactive = previous, previousInactive
		if errors.Is(err, configstore.ErrConflict) {
			err = errors.Join(err, state.refreshShared())
		}
		if errors.Is(err, vault.ErrNeedsConversion) {
			return errors.New(state.messages.Tools.BackupErrVault)
		}
		return fmt.Errorf(state.messages.StatusSaveFailedFmt, state.vaultErrorText(err))
	}
	if !previous.sameRevision(next) {
		state.sync = previous
		state.replaceSyncTarget(next)
	}
	fields := changedSavedFields(saved, *state.lastSaved())
	state.configurationSaved(fields, false, false)
	return nil
}

func (state *State) activateSyncTarget(index int) {
	target := state.syncInactive[index]
	inactive := slices.Delete(slices.Clone(state.syncInactive), index, index+1)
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
	case syncSFTP:
		state.openSFTPConfigure(target)
	default:
		state.openSyncConfigure(target)
	}
}

func (state *State) confirmRemoveSyncTarget(target syncState) {
	m := state.messages.Tools
	state.openForm(formDialog{
		title: m.SyncRemoveServer, description: fmt.Sprintf(m.SyncRemoveServerFmt, state.syncTargetLocation(target)),
		submit: m.SyncRemove, danger: true, initial: hitFormCancel,
		run: func(state *State, _ *formDialog) string {
			index := state.inactiveSyncIndex(target.id)
			if index < 0 || !state.syncInactive[index].sameRevision(target) {
				return m.SyncTargetChanged
			}
			changes := []vault.Change{{Name: target.backupSecretName(), Delete: true}}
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
		page.actionRowFlow(state.syncTargetLocation(target), "", false,
			components.ButtonAction{ID: syncTargetAction("use", target.id), Label: m.SyncUseServer},
			components.ButtonAction{ID: syncTargetAction("edit", target.id), Label: m.SyncEdit},
			components.ButtonAction{ID: syncTargetAction("remove", target.id), Label: m.SyncRemove},
		)
	}
}
