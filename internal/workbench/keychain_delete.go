package workbench

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/configstore"
	"motty/internal/vault"
)

// One immutable-in-practice review shared by key and identity deletion.
type keychainDeleteReview struct {
	keys    bool
	ids     []string
	confirm bool
}

type reviewedKey struct {
	identity identityRecord
	hosts    []string
	links    []string
}

func keyFingerprintUse(identity identityRecord, hosts []Host, credentials []credential) (hostsUsing, identitiesUsing []string) {
	path := filepath.Clean(identity.Path)
	for _, host := range hosts {
		explicitlyUsesKey := host.Auth == authPrivateKey && identity.Fingerprint != "" && host.Identity == identity.Fingerprint
		usesConfiguredFile := host.Protocol.usesSSH() && (host.Auth == authAutomatic || host.Auth == authPrivateKey) && host.SSHOptions != nil &&
			slices.ContainsFunc(host.SSHOptions.IdentityFiles, func(file string) bool { return filepath.Clean(file) == path })
		if explicitlyUsesKey || usesConfiguredFile {
			hostsUsing = append(hostsUsing, host.Label)
		}
	}
	for _, entry := range credentials {
		if entry.usesKey() && identity.Fingerprint != "" && entry.Key == identity.Fingerprint {
			identitiesUsing = append(identitiesUsing, entry.Name)
			for _, host := range hosts {
				if host.Credential == entry.ID {
					hostsUsing = append(hostsUsing, host.Label)
				}
			}
		}
	}
	return uniqueStrings(hostsUsing), identitiesUsing
}

func uniqueStrings(values []string) []string {
	unique := values[:0]
	for _, value := range values {
		if !slices.Contains(unique, value) {
			unique = append(unique, value)
		}
	}
	return unique
}

func (state *State) reviewedKeys() []reviewedKey {
	items := state.selectedKeyRecords()
	review := make([]reviewedKey, 0, len(items))
	for _, identity := range items {
		hosts, identities := keyFingerprintUse(identity, state.hosts, state.credentials)
		review = append(review, reviewedKey{identity: identity, hosts: hosts, links: identities})
	}
	return review
}

func (state *State) askDeleteSelectedKeys() {
	reviewed := state.reviewedKeys()
	if len(reviewed) == 0 {
		return
	}
	var selected []string
	for _, item := range reviewed {
		selected = append(selected, item.identity.Path)
	}
	state.keychainDeleteReview = keychainDeleteReview{keys: true, ids: selected, confirm: len(state.eligibleKeyPaths(selected)) > 0}
	state.modal = modalDeleteRule
}

func (state *State) askDeleteSelectedCredentials() {
	ids := state.credentialSelection.selectedIDs()
	if len(ids) == 0 {
		return
	}
	state.keychainDeleteReview = keychainDeleteReview{ids: slices.Clone(ids), confirm: true}
	state.modal = modalDeleteRule
}

func (state *State) eligibleKeyPaths(paths []string) []string {
	var eligible []string
	for _, item := range state.reviewedKeyPaths(paths) {
		if len(item.hosts)+len(item.links) == 0 {
			eligible = append(eligible, item.identity.Path)
		}
	}
	return eligible
}

func (state *State) clickKeychainDeleteReview(id gfx.ID) bool {
	if state.modal != modalDeleteRule || len(state.keychainDeleteReview.ids) == 0 {
		return false
	}
	switch id {
	case hitKeysDeleteReviewConfirm:
		review := state.keychainDeleteReview
		if err := state.refreshShared(); err != nil {
			state.status = fmt.Sprintf(state.messages.StatusSaveFailedFmt, err)
			return true
		}
		if review.keys && len(state.eligibleKeyPaths(review.ids)) == 0 || !review.keys && !review.confirm {
			return true
		}
		state.closeModal()
		if review.keys {
			state.deleteSelectedKeys(review.ids)
		} else {
			state.deleteSelectedCredentials(review.ids)
		}
	case hitKeysDeleteReviewCancel, hitKeysDeleteReviewClose, hitKeysDeleteReviewDismiss:
		state.closeModal()
	default:
		return false
	}
	return true
}

func (state *State) declareKeychainDeleteReview() {
	review := state.keychainDeleteReview
	if state.modal != modalDeleteRule || len(review.ids) == 0 {
		return
	}
	messages := state.messages
	var title, description, confirm string
	var details []string
	confirmEnabled := review.confirm
	if review.keys {
		reviewed := state.reviewedKeyPaths(review.ids)
		eligible := len(state.eligibleKeyPaths(review.ids))
		confirmEnabled = eligible > 0
		for _, item := range reviewed {
			if len(item.hosts)+len(item.links) == 0 {
				details = append(details, item.identity.Name+" — "+messages.Keychain.BatchDeleteUnused)
				continue
			}
			var references []string
			if len(item.hosts) > 0 {
				references = append(references, fmt.Sprintf(messages.Keychain.BatchDeleteUsedFmt, strings.Join(item.hosts, ", ")))
			}
			if len(item.links) > 0 {
				references = append(references, fmt.Sprintf(messages.Keychain.BatchDeleteIdentitiesFmt, strings.Join(item.links, ", ")))
			}
			part := strings.Join(references, "; ")
			details = append(details, item.identity.Name+" — "+part)
		}
		title = messages.Keychain.BatchDeleteTitle
		description = fmt.Sprintf(messages.Keychain.BatchDeleteDescriptionFmt, len(reviewed))
		confirm = fmt.Sprintf("%s (%d)", messages.Keychain.RemoveSelected, eligible)
		if eligible == 0 {
			confirm = messages.Cancel
		}
	} else {
		selection := messages.Credentials.Selection
		title, confirm = selection.DeleteSelectedTitle, selection.DeleteSelected
		description = fmt.Sprintf(selection.DeleteSelectedFmt, len(review.ids))
		for _, id := range review.ids {
			if identity, ok := state.credentialByID(id); ok {
				uses := state.credentialUses(identity.ID)
				useText := messages.Credentials.UsedByNone
				if uses > 0 {
					useText = fmt.Sprintf(messages.Credentials.DeleteInUseFmt, uses)
				}
				details = append(details, fmt.Sprintf("%s — %s", identity.Name, useText))
			}
		}
	}
	width := min(float32(560), max(float32(360), dialogViewport().Width-24))
	listHeight := float32(max(1, min(len(details), 5)) * 52)
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), dialogViewport(), width, description, listHeight)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Description: description, Width: width, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitKeysDeleteReviewDismiss, CloseID: hitKeysDeleteReviewClose,
		InitialFocusID: hitKeysDeleteReviewCancel,
	})
	dialog.Body(func() {
		pal := state.pal
		ui.Scroll().Grow(1).MinHeight(0).FillWidth().Scrollbars().Children(func() {
			for _, line := range details {
				ui.Column().FillWidth().Height(48).Gap(3).PadSides(4, 8, 4, 8).MarginSides(1, 0, 1, 0).
					Background(pal.surface).Radius(radius.control).Children(func() {
					name, detail, _ := strings.Cut(line, " — ")
					ui.Text(name).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(pal.text)
					ui.Text(detail).FontSize(metrics.FontSizeS).Color(pal.muted).Ellipsis()
				})
			}
		})
	})
	dialog.Footer(func() {
		state.dialogActionFooter(
			components.ButtonAction{ID: hitKeysDeleteReviewCancel, Label: messages.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitKeysDeleteReviewConfirm, Label: confirm, Variant: components.ButtonDanger, Disabled: !confirmEnabled},
		)
	})
}

func (state *State) reviewedKeyPaths(paths []string) []reviewedKey {
	review := make([]reviewedKey, 0, len(paths))
	for _, path := range paths {
		for _, identity := range state.identities {
			if identity.Path != path {
				continue
			}
			hosts, linkedIdentities := keyFingerprintUse(identity, state.hosts, state.credentials)
			review = append(review, reviewedKey{identity: identity, hosts: hosts, links: linkedIdentities})
			break
		}
	}
	return review
}

func (state *State) deleteSelectedKeys(paths []string) {
	if vaultFile := state.secrets.vault; vaultFile != nil && vaultFile.NeedsConversion() {
		state.openVaultUnlock(nil, func() { state.deleteSelectedKeys(paths) })
		return
	}
	var identities []identityRecord
	for _, item := range state.reviewedKeyPaths(paths) {
		if len(item.hosts)+len(item.links) == 0 {
			identities = append(identities, item.identity)
		}
	}
	if len(identities) == 0 {
		state.keySelection.clear(&state.keysTable)
		return
	}
	changes := make([]vault.Change, 0, len(identities)*2)
	removed := make(map[string]bool, len(identities))
	for _, identity := range identities {
		removed[identity.Path] = true
		if identity.Stored {
			changes = append(changes, vault.Change{Name: identity.Path, Delete: true}, vault.Change{Name: passphraseSecretName(identity.Path), Delete: true})
		}
	}
	previous := slices.Clone(state.identities)
	previousSelected := state.selectedIdentityID
	previousCount := state.identityCountText
	previousSelectionRows := slices.Clone(state.keySelection.rows)
	previousSelectionIDs := state.keySelection.selectedIDs()
	previousSelectionActive := state.keySelection.active
	previousSelectionInitialized := state.keySelection.initialized
	previousSaved := *state.lastSaved()
	state.identities = slices.DeleteFunc(slices.Clone(state.identities), func(identity identityRecord) bool { return removed[identity.Path] })
	state.selectedIdentityID = 0
	if len(state.identities) > 0 {
		state.selectedIdentityID = state.identities[0].ID
	}
	state.keySelection.rows = nil
	state.keySelection.checked.Clear()
	state.keySelection.active = ""
	state.keySelection.initialized = false
	state.refreshIdentityCount()
	commit := func() error {
		return state.saveWithResultModeRecoveryKinds(false, false, false, []string{"host", "credential"})
	}
	var err error
	if len(changes) == 0 {
		err = commit()
	} else if state.secrets.vault == nil {
		err = vault.ErrUnavailable
	} else {
		err = state.secrets.vault.ApplyWithCommit(changes, commit)
	}
	if err != nil {
		state.identities, state.selectedIdentityID, state.identityCountText = previous, previousSelected, previousCount
		state.keySelection.rows = previousSelectionRows
		state.keySelection.selectIDs(previousSelectionIDs)
		state.keySelection.active = previousSelectionActive
		state.keySelection.initialized = previousSelectionInitialized
		if errors.Is(err, configstore.ErrConflict) {
			if refreshErr := state.refreshShared(); refreshErr != nil {
				err = errors.Join(err, fmt.Errorf("reload configuration after conflict: %w", refreshErr))
			}
			state.keySelection.rows = nil
			state.keySelection.clear(&state.keysTable)
			state.keySelection.initialized = false
		}
		state.status = fmt.Sprintf(state.messages.StatusSaveFailedFmt, state.vaultErrorText(err))
		return
	}
	state.configurationSaved(changedSavedFields(previousSaved, *state.lastSaved()), true, true)
	state.status = fmt.Sprintf(state.messages.Keychain.DeleteSelectedFmt, len(identities))
	state.sshSyncFlush()
}

func (state *State) deleteSelectedCredentials(ids []string) {
	selected := make(map[string]bool, len(ids))
	for _, id := range ids {
		if _, ok := state.credentialByID(id); ok {
			selected[id] = true
		}
	}
	if len(selected) == 0 {
		return
	}
	previousCredentials := slices.Clone(state.credentials)
	previousHosts := slices.Clone(state.hosts)
	previousSaved := *state.lastSaved()
	changes := make([]vault.Change, 0, len(selected))
	removed := make(map[string]credential, len(selected))
	for _, identity := range state.credentials {
		if !selected[identity.ID] {
			continue
		}
		removed[identity.ID] = identity
		if !identity.usesKey() {
			changes = append(changes, vault.Change{Name: credentialSecretName(identity.ID), Delete: true})
		}
	}
	for index := range state.hosts {
		previous := previousHosts[index]
		identity, ok := removed[previous.Credential]
		if !ok {
			continue
		}
		updated := previous
		updated.Credential = ""
		if updated.User == "" {
			updated.User = identity.User
		}
		state.hosts[index] = updated
	}
	state.credentials = slices.DeleteFunc(slices.Clone(state.credentials), func(identity credential) bool { return selected[identity.ID] })
	commit := func() error {
		return state.saveWithResultModeRecoveryKinds(false, false, false, []string{"host", "credential"})
	}
	var err error
	if len(changes) == 0 {
		err = commit()
	} else if state.secrets.vault == nil {
		err = commit()
	} else {
		err = state.secrets.vault.ApplyWithCommit(changes, commit)
		if errors.Is(err, vault.ErrKeyLost) {
			// Match single-identity removal: unreadable passwords must not keep the
			// identity record or its host references undeletable.
			err = commit()
		}
	}
	if err != nil {
		state.credentials, state.hosts = previousCredentials, previousHosts
		if errors.Is(err, configstore.ErrConflict) {
			if refreshErr := state.refreshShared(); refreshErr != nil {
				err = errors.Join(err, fmt.Errorf("reload configuration after conflict: %w", refreshErr))
			}
		}
		state.showActionFailure(state.messages.Credentials.DeleteTitle, err,
			fmt.Sprintf(state.messages.Credentials.ErrorVaultFmt, state.vaultErrorText(err)))
		return
	}
	for index, previous := range previousHosts {
		if selected[previous.Credential] {
			state.replaceHost(index, previous, state.hosts[index])
		}
	}
	state.hostDataChanged()
	state.credentialSelection.clear(&state.credentialsTable)
	state.configurationSaved(changedSavedFields(previousSaved, *state.lastSaved()), true, true)
	state.status = fmt.Sprintf(state.messages.Credentials.Selection.DeletedSelectedFmt, len(selected))
	state.sshSyncFlush()
}
