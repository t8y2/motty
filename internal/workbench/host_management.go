package workbench

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"

	"motty/internal/configstore"
	"motty/internal/sshconn"
	"motty/internal/vault"
)

type hostDialogMode uint8

const (
	hostDialogAdd hostDialogMode = iota
	hostDialogEdit
	hostDialogCopy
)

func (state *State) clickHostManagement(id gfx.ID) bool {
	if state.clickHostPrivacy(id) {
		return true
	}
	if state.hostFilterMenu {
		switch {
		case id == hitHostFilterMenuDismiss || id == hitHostFilterMore:
			state.hostFilterMenu = false
		case id.Scope() == hitHostFilterMenuList:
			state.setHostFilter(true, state.hostGroups[uint32(item(id))].Name)
		default:
			state.hostFilterMenu = false
		}
		return true
	}
	if state.hostGroupMenu {
		switch {
		case id == hitHostGroupDismiss || id == hitMoveHostGroup:
			state.hostGroupMenu = false
			state.hostGroupCopy = false
		case id == hitHostGroupNone:
			state.hostGroupMenu = false
			state.applyHostGroupFromMenu("")
		case id == hitHostGroupNew:
			state.hostGroupMenu = false
			state.hostGroupCopy = false
			state.hostGroupEditor = text.Editor{}
			state.groupActions.op = hostGroupMoveHosts
			state.dialogError = ""
			state.modal = modalMoveHostGroup
		case id.Scope() == hitHostGroupItemList:
			if menu := state.moveGroupTree(); menu != nil {
				if group, chosen := menu.Choose(item(id)); chosen {
					state.hostGroupMenu = false
					state.applyHostGroupFromMenu(group)
				}
			} else if index := item(id); index >= 0 && index < len(state.hostGroups) {
				state.hostGroupMenu = false
				state.applyHostGroupFromMenu(state.hostGroups[index].Name)
			}
		default:
			state.hostGroupMenu = false
			state.hostGroupCopy = false
		}
		return true
	}
	if state.activeSection != sectionHosts || state.modal != modalNone {
		return false
	}
	if state.clickHostScopeSelection(id) {
		return true
	}
	if hostID, ok := state.hostIDForSelectionHit(id); ok {
		state.selectedHostID = hostID
		state.toggleHostSelection(hostID)
		return true
	}
	if id.Scope() == hitHostGroupOpenList {
		state.toggleHostGroup(item(id))
		return true
	}
	if state.clickHostChipMenu(id) {
		return true
	}
	if id.Scope() == hitHostFilterList {
		if index := int(item(id)); index < len(state.hostGroups) {
			state.setHostFilter(true, state.hostGroups[index].Name)
		}
		return true
	}
	switch id {
	case hitHostFilterAll:
		state.setHostFilter(false, "")
	case hitHostFilterMore:
		state.hostFilterMenu = true
		state.hostFieldsMenu = false
	case hitHostGroupsExpandAll:
		if state.hostGroupControlsOffered() {
			state.setHostGroupFolds(true)
		}
	case hitHostGroupsCollapseAll:
		if state.hostGroupControlsOffered() {
			state.setHostGroupFolds(false)
		}
	case hitHostSideExpandAll:
		if state.hostSide.visible {
			state.setHostSideFolds(true)
		}
	case hitHostSideCollapseAll:
		if state.hostSide.visible {
			state.setHostSideFolds(false)
		}
	case hitEditHost:
		state.openEditHost()
	case hitConnectSelectedHosts:
		state.openSelectedHostsWorkspace(state.hostSelections)
	case hitCopyHost:
		state.openCopyHost()
	case hitDeleteHost:
		state.openDeleteHosts()
	case hitMoveHostGroup:
		state.captureHostActionIDs()
		state.groupMenu.menu = false
		state.openMoveHostGroupMenu()
	case hitImportMenu:
		state.importMenu = true
		state.hostPrivacy.menu = false
		state.hostFieldsMenu = false
	case hitExportHosts:
		state.exportHostCatalog()
	case hitExportHostsExcel:
		state.exportHostCatalogExcel()
	case hitImportHostCatalog:
		state.importHostCatalog()
	case hitImportHostCatalogExcel:
		state.importHostCatalogExcel()
	default:
		return false
	}
	return true
}

// openSelectedHostsWorkspace connects the checked hosts in one temporary
// workspace, using the layout for their count. Other layouts and saved
// templates stay available from the workspaces page and the new-tab picker.
func (state *State) openSelectedHostsWorkspace(ids []uint32) {
	if !state.selectedHostsWorkspaceEligible(ids) {
		return
	}
	selected := make(map[string]bool, len(ids))
	for _, id := range ids {
		if host, ok := state.hostByID(id); ok {
			selected[host.CatalogID] = true
		}
	}
	catalog := state.workspaceHosts()
	hostIDs := make([]string, 0, len(selected))
	for _, host := range catalog {
		if selected[host.CatalogID] {
			hostIDs = append(hostIDs, host.CatalogID)
		}
	}
	plan, err := PlanWorkspaceLaunch(catalog, hostIDs, DefaultWorkspaceLayout(len(hostIDs)), state.workspacePanes())
	if err != nil {
		state.showActionWarning(state.messages.WorkspaceDraftTemporaryName, state.messages.WorkspaceDraftHostsRequired)
		return
	}
	if err := state.launchTemporaryWorkspacePlan(plan, hostIDs); err != nil {
		state.showActionWarning(state.messages.WorkspaceDraftTemporaryName, state.messages.WorkspaceTemplateApplyFailed)
	}
}

func (state *State) selectedHostsWorkspaceEligible(ids []uint32) bool {
	if len(ids) == 0 || len(ids) > state.workspacePanes() {
		return false
	}
	for _, id := range ids {
		host, ok := state.hostByID(id)
		if !ok || !workspaceHostEligible(host) {
			return false
		}
	}
	return true
}

func (state *State) hostIDForSelectionHit(id gfx.ID) (uint32, bool) {
	if id.Scope() != hitHostCheckList {
		return 0, false
	}
	hostID := uint32(item(id))
	_, ok := state.hostByID(hostID)
	return hostID, ok
}

func (state *State) toggleHostSelection(id uint32) {
	for index, selected := range state.hostSelections {
		if selected != id {
			continue
		}
		copy(state.hostSelections[index:], state.hostSelections[index+1:])
		state.hostSelections = state.hostSelections[:len(state.hostSelections)-1]
		state.refreshHostSelection()
		return
	}
	state.hostSelections = append(state.hostSelections, id)
	state.refreshHostSelection()
}

func (state *State) hostSelected(id uint32) bool {
	for _, selected := range state.hostSelections {
		if selected == id {
			return true
		}
	}
	return false
}

func (state *State) refreshHostSelection() {
	state.hostSelectionText = fmt.Sprintf(state.messages.HostSelectionFmt, len(state.hostSelections))
	state.refreshHostScopeSelection()
}

func (state *State) captureHostActionIDs() {
	state.hostActionIDs = state.hostActionIDs[:0]
	for _, id := range state.hostSelections {
		if _, ok := state.hostByID(id); ok {
			state.hostActionIDs = append(state.hostActionIDs, id)
		}
	}
	if len(state.hostActionIDs) == 0 {
		if _, ok := state.hostByID(state.selectedHostID); ok {
			state.hostActionIDs = append(state.hostActionIDs, state.selectedHostID)
		}
	}
}

func (state *State) openEditHost() {
	// The page checks several hosts and the session manager's list can too, so
	// both open the same dialog that edits the fields they have in common.
	if len(state.hostSelections) > 1 {
		state.openHostsPanelBatchEdit(slices.Clone(state.hostSelections))
		return
	}
	host, ok := state.singleHostAction()
	if !ok {
		return
	}
	state.openEditHostID(host.ID)
}

// editableHostRow resolves the focused row on each page that offers the host menu.
func (state *State) editableHostRow(target gfx.ID) (Host, bool) {
	if state.terminalPage() {
		if target.Scope() != hitNewTabHostList {
			return state.hostsPanelHostFromHit(target)
		}
		return state.newTabHost(item(target))
	} else if state.activeSection == sectionHosts && !state.hostSort.enabled {
		return state.hostForRow(target)
	}
	return Host{}, false
}

func (state *State) openEditHostID(id uint32) {
	host, ok := state.hostByID(id)
	if !ok {
		return
	}
	state.selectedHostID = host.ID
	state.cancelHostTest()
	state.editor.load(host)
	if host.isWSL() {
		state.listWSLDistros()
	}
	state.editor.agentAccess = host.supportsAgent() && state.agentHosts[host.CatalogID]
	state.prepareOTPState(host)
	state.loadExpect(host)
	state.editor.otpOpen = state.editor.otpSaved || state.editor.appendTOTP
	state.editor.advancedOpen = state.editor.advancedOpen || state.editor.agentAccess
	state.hostDialogMode = hostDialogEdit
	state.hostDialogID = host.ID
	state.hostDialogOriginal = &host
	state.dialogError = ""
	state.modal = modalNewHost
	state.prefillHostSecrets()
}

func (state *State) openCopyHost() {
	host, ok := state.singleHostAction()
	if !ok {
		return
	}
	state.openCopyHostID(host.ID)
}

func (state *State) openCopyHostID(id uint32) {
	host, ok := state.hostByID(id)
	if !ok {
		return
	}
	state.selectedHostID = host.ID
	state.cancelHostTest()
	state.editor.load(host)
	if host.isWSL() {
		state.listWSLDistros()
	}
	state.editor.agentAccess = host.isSSH() && state.effectiveAgentHostMode() == agentHostModeAll
	// Duplicating a host does not copy its one-time-code secret.
	state.editor.appendTOTP = false
	state.editor.label = text.Editor{}
	state.editor.label.Insert(fmt.Sprintf(state.messages.HostCopyLabelFmt, host.Label))
	state.hostDialogMode = hostDialogCopy
	state.hostDialogID = host.ID
	state.hostDialogOriginal = nil
	state.dialogError = ""
	state.modal = modalNewHost
	state.prefillHostSecrets()
}

func (state *State) singleHostAction() (Host, bool) {
	if len(state.hostSelections) > 1 {
		return Host{}, false
	}
	if len(state.hostSelections) == 1 {
		return state.hostByID(state.hostSelections[0])
	}
	return state.selectedHost()
}

func (state *State) submitHostDialog() {
	if original := state.hostDialogOriginal; state.hostDialogMode == hostDialogEdit && original != nil {
		current, found := state.hostByID(state.hostDialogID)
		if !found || !reflect.DeepEqual(*original, current) {
			state.dialogError = state.messages.HostEditConflict
			return
		}
	}
	if !state.commitHostGroupQuery() {
		return
	}
	if !state.commitHostTagQuery() {
		return
	}
	ignoreID := uint32(0)
	if state.hostDialogMode == hostDialogEdit {
		ignoreID = state.hostDialogID
	}
	state.editor.defaultSSHUsername = state.newSSHHostDefaultUser()
	if message := state.editor.validate(state.hosts, ignoreID, state.messages); message != "" {
		state.dialogError = message
		return
	}
	var previous, source *Host
	if state.hostDialogMode == hostDialogEdit {
		if index := state.hostIndex(state.hostDialogID); index >= 0 {
			old := state.hosts[index]
			previous, source = &old, &old
		}
	} else if state.hostDialogMode == hostDialogCopy {
		if index := state.hostIndex(state.hostDialogID); index >= 0 {
			original := state.hosts[index]
			source = &original
		}
	}
	if state.hostDialogMode == hostDialogEdit && previous == nil {
		state.modal = modalNone
		return
	}
	if message := state.otpPrecheck(); message != "" {
		state.dialogError = message
		state.editor.otpOpen = true
		return
	}
	if message := state.hostProxyPrecheck(); message != "" {
		state.dialogError = message
		return
	}
	candidateID := state.nextHostID
	if previous != nil {
		candidateID = previous.ID
	}
	candidate := state.editor.host(candidateID)
	if previous != nil {
		candidate.CatalogID = previous.CatalogID
		// What a server is and did is a fact about that server: another
		// address or port is not it. A host that now points somewhere else
		// keeps no system badge until the new endpoint answers, and starts
		// over with what it has learned about probes.
		if sameDestination(candidate, *previous) {
			if !candidate.isWSL() && !previous.isWSL() {
				candidate.System = previous.System
			}
			candidate.ProbesAnswered = previous.ProbesAnswered
			candidate.ProbesRefused = previous.ProbesRefused
		}
	} else {
		used := make(map[string]struct{}, len(state.hosts))
		for _, host := range state.hosts {
			if host.CatalogID != "" {
				used[host.CatalogID] = struct{}{}
			}
		}
		// The form fills in the ID that the address would give; a host that is
		// being created takes one of its own instead.
		candidate.CatalogID = freshCatalogID(used)
	}
	passwordChanges, failure := state.hostDialogPasswordChanges(candidate, source)
	if failure != "" {
		state.dialogError = failure
		return
	}
	proxyNote, proxyChanges, failure := state.hostProxyChanges(candidate, previous, source)
	if failure != "" {
		if state.editor.protocol.usesSSH() {
			state.editor.advancedOpen = true
		}
		state.dialogError = failure
		return
	}
	passphraseChanges, failure := state.hostPassphraseChanges()
	if failure != "" {
		state.dialogError = failure
		return
	}
	otpChanges, failure := state.hostDialogOTPChanges(candidate)
	if failure != "" {
		state.editor.otpOpen = true
		state.dialogError = failure
		return
	}
	loginPasswordChanges, failure := state.hostLoginPasswordChanges(candidate, source)
	if failure != "" {
		if state.editor.protocol == protocolSSH {
			state.editor.advancedOpen = true
		}
		state.dialogError = failure
		return
	}
	steps, failure := state.expectChanges(&candidate, previous)
	if failure != "" {
		if state.editor.protocol == protocolSSH {
			state.editor.advancedOpen = true
		}
		state.dialogError = failure
		return
	}
	if len(loginPasswordChanges) > 0 && !loginPasswordChanges[0].Delete {
		// Only entering the password can authorize a new destination or menu.
		// Keep the original approval on edits so replaceHost can pause it.
		if !state.editor.loginPassword.AtSavePoint() {
			candidate.loginSteps.Command = state.menuApproval(candidate)
		} else if previous != nil {
			candidate.loginSteps.Command = previous.loginSteps.Command
		} else if source != nil && source.loginSteps.Command != "" {
			// A copy has its own catalog ID and never goes through replaceHost.
			candidate.loginSteps.Command = pausedMenu
		}
	} else if previous != nil && len(loginPasswordChanges) == 0 {
		// With the vault unavailable, never transfer a menu password to
		// edited replies or a different destination.
		if previous.loginSteps.Command != "" && state.menuApproval(candidate) != state.menuApproval(*previous) {
			state.editor.advancedOpen = true
			state.dialogError = state.expectText().unreadable
			return
		}
		candidate.loginSteps.Command = previous.loginSteps.Command
	}
	changes := append(passwordChanges, proxyChanges...)
	changes = append(changes, steps...)
	changes = append(changes, loginPasswordChanges...)
	changes = append(changes, passphraseChanges...)
	changes = append(changes, otpChanges...)
	// The vault transaction below saves the host while it holds the vault lock.
	// Other windows must not reload their settings until that lock is gone, so
	// the save is quiet and this save's snapshot is announced after it returns.
	before := *state.lastSaved()
	if state.hostDialogMode == hostDialogEdit {
		previousAgentMode := state.agentHostMode
		previousAgentAccess, hadAgentAccess := state.agentHosts[candidate.CatalogID]
		if state.editor.agentAccessChanged {
			state.agentHostMode = agentHostModeFollow
		}
		// Editing may open or close the host's existing entry to agents.
		state.setAgentAccess(candidate, state.editor.agentAccess)
		rollbackAgentAccess := func() {
			state.agentHostMode = previousAgentMode
			if hadAgentAccess {
				state.agentHosts[candidate.CatalogID] = previousAgentAccess
				return
			}
			delete(state.agentHosts, candidate.CatalogID)
		}
		var commitErr error
		if len(changes) == 0 {
			commitErr = state.saveEditedHost(candidate, *previous, true)
		} else {
			vaultFile := state.secrets.vault
			if vaultFile == nil {
				rollbackAgentAccess()
				state.dialogError = state.messages.Tools.ProxyErrorNoVault
				return
			}
			// The secrets and the host are written under one lock: a host the
			// store refuses must not leave the new password behind. The save
			// cannot reload the other windows itself: that reads the vault.
			commitErr = vaultFile.ApplyWithCommit(changes, func() error {
				return state.saveEditedHost(candidate, *previous, false)
			})
		}
		if commitErr != nil {
			rollbackAgentAccess()
			if errors.Is(commitErr, configstore.ErrConflict) {
				// Roll back staged values and release any vault lock before reading
				// the winning configuration. Leave the form and its draft open.
				_ = state.refreshShared()
				state.dialogError = state.messages.HostEditConflict
				return
			}
			state.hostCommitFailed(commitErr, len(proxyChanges) > 0)
			return
		}
		state.editor.keyLostError = ""
		if len(changes) > 0 {
			// The transaction has released the vault lock: the other windows can
			// now read the configuration and the identities the save wrote.
			state.configurationSaved(changedSavedFields(before, *state.lastSaved()), false, false)
		}
		// The secret is already in the vault transaction. Say so only after
		// that call has released the lock, and in the same order as a new host.
		state.noteOTPCommit(candidate)
		state.appendStatusNote(proxyNote)
		state.editor.password, state.editor.passphrase, state.editor.loginPassword = text.Editor{}, text.Editor{}, text.Editor{}
		state.editor.proxyPassword = ""
		state.cancelHostTest()
		state.dialogError = ""
		state.restoreAfterHostDialog()
		return
	}
	commit := func() error {
		return state.saveNewHostFromDialog(candidate, true)
	}
	var commitErr error
	if len(changes) == 0 {
		commitErr = commit()
	} else {
		vaultFile := state.secrets.vault
		if vaultFile == nil {
			state.dialogError = state.messages.Tools.ProxyErrorNoVault
			return
		}
		// ApplyWithCommit holds the vault lock while writing the configuration.
		// A conflict and the other windows' reload must happen only after that
		// call releases the lock, or they may try to read the vault recursively.
		commit = func() error {
			return state.saveNewHostFromDialog(candidate, false)
		}
		commitErr = vaultFile.ApplyWithCommit(changes, commit)
		if commitErr != nil && errors.Is(commitErr, configstore.ErrConflict) {
			if refreshErr := state.refreshShared(); refreshErr != nil {
				commitErr = errors.Join(commitErr, fmt.Errorf("reload configuration after conflict: %w", refreshErr))
			}
		}
	}
	if commitErr != nil {
		state.hostCommitFailed(commitErr, len(proxyChanges) > 0)
		return
	}
	state.editor.keyLostError = ""
	host := candidate
	if len(changes) > 0 {
		// The transaction has released the vault lock: the other windows can
		// now read the configuration and the identities the save wrote.
		state.configurationSaved(changedSavedFields(before, *state.lastSaved()), false, false)
	}
	state.editor.password, state.editor.passphrase, state.editor.loginPassword = text.Editor{}, text.Editor{}, text.Editor{}
	state.editor.proxyPassword = ""
	state.cancelHostTest()
	state.dialogError = ""
	if state.hostDialogMode == hostDialogCopy {
		state.status = state.messages.HostCopied + host.Label
		state.refreshProxies()
	} else {
		state.status = state.messages.StatusHostAdded + host.Label
	}
	state.noteOTPCommit(host)
	state.appendStatusNote(proxyNote)
	state.hostDataChanged()
	state.restoreAfterHostDialog()
}

// A vault write gets its version stamp from the configuration database
// before the host commit runs. Either step can discover database damage.
// Never offer to forget credentials for that failure.
func (state *State) hostCommitFailed(err error, proxyChanged bool) {
	var saveErr *hostConfigCommitError
	switch {
	case configstore.IsCorrupt(err) && !errors.Is(err, vault.ErrRollbackFailed):
		state.dialogError = state.messages.ConfigDamaged
	case errors.As(err, &saveErr):
		if state.hostDialogMode == hostDialogEdit {
			state.dialogError = fmt.Sprintf(state.messages.HostEditSaveFailedFmt, err)
			state.showActionFailure(state.messages.EditHostTitle, err, state.messages.ActionFeedback.ChangeSaveFailed)
		} else {
			state.dialogError = fmt.Sprintf(state.messages.HostSaveFailedFmt, err)
		}
	case errors.Is(err, vault.ErrNeedsConversion) && proxyChanged:
		state.dialogError = state.messages.Tools.ProxyPasswordLocked
	default:
		state.dialogError = state.hostPasswordSaveError(err)
	}
	state.noteKeyLostError(err)
}

type hostConfigCommitError struct {
	err error
}

func (err *hostConfigCommitError) Error() string { return err.err.Error() }
func (err *hostConfigCommitError) Unwrap() error { return err.err }

// saveNewHostFromDialog stages a new host, writes it, and removes the staged
// UI state again if the store refuses it. The caller only closes the dialog
// after this returns nil, so the list cannot claim a host that will disappear
// at restart.
func (state *State) saveNewHostFromDialog(candidate Host, refreshConflict bool) error {
	previousNextHostID, previousSelection := state.nextHostID, state.selectedHostID
	previousNextProxyID := state.nextProxyID
	previousAgentMode := state.agentHostMode
	previousAgentAccess, hadAgentAccess := state.agentHosts[candidate.CatalogID]
	agentAccess := state.editor.agentAccess
	if state.editor.agentAccessChanged {
		state.agentHostMode = agentHostModeFollow
	}
	state.setAgentAccess(candidate, agentAccess)
	state.nextHostID++
	state.hosts = append(state.hosts, candidate)
	state.selectedHostID = candidate.ID
	var copiedRouteID uint32
	if route, ok := state.hostCopyRoute(candidate); ok {
		route.ID = max(state.nextProxyID, highestProxyNumber(state.proxies))
		state.nextProxyID = route.ID + 1
		state.proxies = append(state.proxies, route)
		copiedRouteID = route.ID
	}
	rollback := func() {
		state.agentHostMode = previousAgentMode
		if copiedRouteID != 0 {
			if state.nextProxyID == copiedRouteID+1 {
				state.nextProxyID = previousNextProxyID
			}
			for index := range state.proxies {
				if state.proxies[index].ID == copiedRouteID && state.proxies[index].TargetID == candidate.ID {
					state.proxies = append(state.proxies[:index], state.proxies[index+1:]...)
					break
				}
			}
			state.refreshProxies()
		}
		index := state.hostDialogCandidateIndex(candidate)
		if index >= 0 {
			state.hosts = append(state.hosts[:index], state.hosts[index+1:]...)
			if state.nextHostID == previousNextHostID+1 {
				state.nextHostID = previousNextHostID
			}
			if hadAgentAccess {
				state.agentHosts[candidate.CatalogID] = previousAgentAccess
			} else {
				delete(state.agentHosts, candidate.CatalogID)
			}
		}
		// A conflict refresh may already have replaced this window with what
		// reached the store first. Its host records and agent permissions are the
		// newer values, but the staged selection still has to be repaired.
		if state.selectedHostID == candidate.ID {
			state.selectedHostID = previousSelection
		}
		if _, ok := state.hostByID(state.selectedHostID); state.selectedHostID != 0 && !ok {
			state.selectedHostID = 0
		}
	}
	save := state.saveWithResult
	if !refreshConflict {
		save = state.saveWithResultWithoutRefresh
	}
	if err := save(); err != nil {
		rollback()
		return &hostConfigCommitError{err: err}
	}
	if state.hostDialogCandidateIndex(candidate) < 0 {
		rollback()
		return &hostConfigCommitError{err: errors.New(state.messages.HostSaveMissing)}
	}
	return nil
}

func (state *State) hostDialogCandidateIndex(candidate Host) int {
	for index, host := range state.hosts {
		if host.ID == candidate.ID && host.CatalogID == candidate.CatalogID && sameHost(host, candidate) {
			return index
		}
	}
	return -1
}

// saveEditedHost puts updated in the place of previous and writes it. A store
// that refuses the write puts the host and everything that followed it back, so
// that the dialog can stay open rather than claim an edit the next start would
// not have.
func (state *State) saveEditedHost(updated, previous Host, notify bool) error {
	index := state.hostIndex(previous.ID)
	if index < 0 || state.hosts[index].CatalogID != previous.CatalogID {
		return &hostConfigCommitError{err: errors.New(state.messages.HostSaveMissing)}
	}
	updated = state.replaceHost(index, previous, updated)
	// A host edit must not report success after dropping a conflicting shared
	// change. Check the saved record in the same transaction, even for a no-op.
	key := configstore.Key{Kind: kindHost, ID: previous.CatalogID}
	if err := state.saveWithResultModeRecovery(notify, false, notify, key); err != nil {
		state.replaceHost(index, updated, previous)
		return &hostConfigCommitError{err: err}
	}
	state.status = state.messages.HostUpdated + updated.Label
	state.hostDataChanged()
	return nil
}

// replaceHost puts updated in the place of previous, the host at index, and
// brings what kept a copy of it in step: the tabs open on it, its forwards and
// the lists that show it.
func (state *State) replaceHost(index int, previous, updated Host) Host {
	// Edits outside the host dialog carry the old approval, even when the
	// destination or credentials change. Keep the plan for review only.
	if key := previous.loginSteps.Approval; key != "" && updated.loginSteps.Approval == key &&
		(!sameEndpoint(previous, updated) || previous.Credential != updated.Credential || previous.Identity != updated.Identity) {
		updated.loginSteps = savedLoginSteps{Draft: key}
	}
	state.pauseChangedMenu(&updated)
	state.hosts[index] = updated
	for index := range state.sessions {
		session := &state.sessions[index]
		if session.HostID != updated.ID {
			continue
		}
		// A login the tab was asked for outlives the edit while the host
		// still names none.
		session.host = state.withAskedUser(session.host, updated)
		if previous.Label != updated.Label {
			state.renameSession(session, updated.Label)
		}
		if session.conn == nil {
			session.Address = state.sessionAddress(session.host)
		}
	}
	// A forward belongs to a destination, not to one host: while another host
	// still connects where this one did, the forward stays with it.
	forwardsFollow := !state.endpointShared(previous, previous.ID)
	for index := range state.forwards {
		forward := &state.forwards[index]
		if !forward.matchesHost(previous) {
			continue
		}
		if !forwardsFollow {
			// A rename still reaches the forwards saved with this host, unless
			// another host here has the old name and may be the one they meant.
			labelShared := slices.ContainsFunc(state.hosts, func(host Host) bool {
				return host.ID != previous.ID && host.Label == previous.Label && forward.matchesHost(host)
			})
			if !labelShared && forward.HostLabel == previous.Label && forward.matchesHost(updated) {
				forward.HostLabel = updated.Label
			}
			continue
		}
		forward.HostLabel = updated.Label
		forward.HostAddress = updated.Address
		forward.HostUser = updated.User
		forward.HostPort = updated.Port
	}
	// A background tunnel follows its host like a tab does: a live transport
	// stays, and a retry dials where the host now points.
	for _, tunnel := range state.forwardTunnels {
		if tunnel.host.ID != updated.ID {
			continue
		}
		tunnel.host = updated
		tunnel.session.host = updated
		if tunnel.session.conn == nil {
			tunnel.session.Address = state.sessionAddress(updated)
		}
	}
	state.rebuildTabOptions()
	state.refreshForwards()
	state.refreshProxies()
	return updated
}

// hostPasswordSecretName is where the password of a host is kept, and false for a
// host that signs in without one. It is kept under the host, not its address:
// editing the address or the login moves nothing, deleting the host deletes it,
// and a copy of the host has a password of its own.
func hostPasswordSecretName(host Host) (string, bool) {
	switch host.Protocol {
	case protocolSSH, protocolSFTP:
		if !host.Auth.usesPassword() {
			return "", false
		}
	case protocolTelnet, protocolVNC, protocolRDP, protocolSPICE, protocolFTP:
	default:
		return "", false
	}
	return hostSecretName(host.CatalogID, hostPasswordPartFor(host)), true
}

// hostPasswordPartFor identifies the authentication account independently of
// the catalog identity assigned to an edited or copied host.
func hostPasswordPartFor(host Host) string {
	if host.Protocol == protocolVNC && !host.tunneled() && host.User != "" {
		return vncSystemPasswordPart(host.User)
	}
	return hostPasswordPart
}

// vncPasswordAccountChanged reports whether a VNC edit or copy targets a different password.
func vncPasswordAccountChanged(source *Host, current Host) bool {
	return source != nil && source.Protocol == protocolVNC && current.Protocol == protocolVNC &&
		hostPasswordPartFor(*source) != hostPasswordPartFor(current)
}

// hostDialogPasswordChanges plans what the form's password field does to the
// vault: the text in it is the host's password. A field that held the saved
// password and was emptied removes it; a field that never showed it (the vault
// could not be read) leaves it alone. The secret never becomes part of Host; the
// caller applies these changes atomically with the proxy login.
func (state *State) hostDialogPasswordChanges(host Host, source *Host) (changes []vault.Change, failure string) {
	name, hasPassword := hostPasswordSecretName(host)
	typed := state.editor.password.String()
	editing := state.hostDialogMode == hostDialogEdit && source != nil
	if state.hostTakesCredential() {
		// The password is the saved one's. What the host kept of its own is left
		// as it is, for the day the host goes back to it.
		return nil, ""
	}
	if state.editor.passwordSaved && vncPasswordAccountChanged(source, host) {
		previous, _ := hostPasswordSecretName(*source)
		if typed == "" {
			return nil, "" // changing the account must not delete another account's secret
		}
		if state.secrets.vault != nil {
			value, found, err := state.secrets.vault.Get(previous)
			if err != nil {
				return nil, state.hostPasswordSaveError(err)
			}
			if found && typed == value {
				return nil, state.messages.Desktop.VNCAccountPasswordChanged
			}
		}
	}
	switch {
	case hasPassword && typed != "":
		if state.secrets.vault == nil {
			return nil, state.hostPasswordSaveError(vault.ErrUnavailable)
		}
		changes = append(changes, vault.Change{Name: name, Value: typed})
	case editing && state.editor.passwordSaved && state.secrets.vault != nil:
		// Emptied by the user, or no longer a host that has a password.
		if previous, had := hostPasswordSecretName(*source); had {
			changes = append(changes, vault.Change{Name: previous, Delete: true})
		}
	}
	if editing && source.Protocol != host.Protocol && state.secrets.vault != nil {
		if previous, had := hostPasswordSecretName(*source); had && previous != name {
			changes = append(changes, vault.Change{Name: previous, Delete: true})
		}
		if source.Protocol == protocolVNC && state.secrets.vault.Len() > 0 {
			names, err := state.secrets.vault.Names()
			if err != nil {
				return nil, state.hostPasswordSaveError(err)
			}
			prefix := hostSecretName(source.CatalogID, "vnc-system-password:")
			for _, saved := range names {
				if strings.HasPrefix(saved, prefix) {
					changes = append(changes, vault.Change{Name: saved, Delete: true})
				}
			}
		}
	}
	return changes, ""
}

// hostPassphraseChanges plans the passphrase typed for the key the host is
// pinned to. It is kept under the key, as the Keychain page keeps it, so every
// host that uses the key and the page itself see the same one. A passphrase that
// does not open the key is refused here, as there: it would only fail at the
// next connection.
func (state *State) hostPassphraseChanges() (changes []vault.Change, failure string) {
	typed := state.editor.passphrase.String()
	if typed == "" || !state.hostAsksKeyPassphrase() {
		return nil, ""
	}
	identity, ok := state.identityForFingerprint(state.editor.identity)
	if !ok {
		return nil, ""
	}
	if state.secrets.vault == nil {
		return nil, state.messages.VaultUnavailable
	}
	secret := []byte(typed)
	err := state.keyPassphraseOpens(identity, secret)
	clear(secret)
	if err != nil {
		return nil, state.messages.KeyPassphraseWrong
	}
	return []vault.Change{{Name: passphraseSecretName(identity.Path), Value: typed}}, ""
}

func (state *State) appendStatusNote(note string) {
	if note != "" {
		state.status += " " + note
	}
}

func (state *State) hostPasswordSaveError(err error) string {
	return fmt.Sprintf(state.messages.VaultSaveFailedFmt, state.vaultErrorText(err))
}

// noteKeyLostError remembers the error the dialog now shows when the save failed
// because the vault's key is gone.
func (state *State) noteKeyLostError(err error) {
	state.editor.keyLostError = ""
	if errors.Is(err, vault.ErrKeyLost) {
		state.editor.keyLostError = state.dialogError
	}
}

// isHostDialogKeyLost reports whether the error on screen is the key-lost one,
// the only one the vault's "forget all" way out answers.
func (state *State) isHostDialogKeyLost() bool {
	return state.dialogError != "" && (state.dialogError == state.editor.keyLostError || state.dialogError == state.hostPasswordSaveError(vault.ErrKeyLost))
}

// hostErrorInBody reports whether the dialog's error lies in the form's body
// rather than the footer: the key-lost one, which carries the vault's "forget
// all" button under its text. Every other error is the footer's status line.
func (state *State) hostErrorInBody() bool { return state.isHostDialogKeyLost() }

func (state *State) hostIndex(id uint32) int {
	for index := range state.hosts {
		if state.hosts[index].ID == id {
			return index
		}
	}
	return -1
}

func (state *State) openDeleteHosts() {
	state.captureHostActionIDs()
	state.openDeleteCapturedHosts()
}

func (state *State) openDeleteCapturedHosts() {
	state.hostsPanel.batchDelete = false
	state.hostDeleteEmptyGroups = false
	if len(state.hostActionIDs) == 0 {
		return
	}
	if message := state.hostReferenceError(state.hostActionIDs); message != "" {
		state.showActionWarning(state.messages.DeleteHostTitle, message)
		return
	}
	state.dialogError = ""
	state.hostDialogText = fmt.Sprintf(state.messages.DeleteHostDescriptionFmt, len(state.hostActionIDs))
	if routes := state.hostProxyRouteCount(state.hostActionIDs); routes > 0 {
		state.hostDialogText = fmt.Sprintf(state.messages.DeleteHostRoutesFmt, len(state.hostActionIDs), routes)
	}
	state.modal = modalDeleteHost
}

// hostProxyRouteCount is how many jump routes use one of the hosts, as either
// end. Deleting a host removes those routes with it.
func (state *State) hostProxyRouteCount(ids []uint32) int {
	count := 0
	for _, route := range state.proxies {
		if containsHostID(ids, route.TargetID) || containsHostID(ids, route.JumpID) {
			count++
		}
	}
	return count
}

func (state *State) hostReferenceError(ids []uint32) string {
	for _, id := range ids {
		host, ok := state.hostByID(id)
		if !ok {
			continue
		}
		for _, forward := range state.forwards {
			if forward.matchesHost(host) && !state.endpointShared(host, ids...) {
				return fmt.Sprintf(state.messages.HostDeleteBlockedForwardFmt, host.Label)
			}
		}
		for _, session := range state.sessions {
			if session.HostID == id {
				return fmt.Sprintf(state.messages.HostDeleteBlockedSessionFmt, host.Label)
			}
		}
	}
	return ""
}

func (state *State) clickDeleteHostDialog(id gfx.ID) {
	switch id {
	case hitHostDeleteDismiss, hitHostDeleteClose, hitHostDeleteCancel:
		state.modal = modalNone
		state.dialogError = ""
		state.hostDeleteEmptyGroups = false
	case hitHostDeleteEmptyGroups:
		if len(state.emptiedHostGroups(state.hostActionIDs)) > 0 {
			state.hostDeleteEmptyGroups = !state.hostDeleteEmptyGroups
		}
	case hitHostDeleteConfirm:
		batch, count := state.hostsPanel.batchDelete, len(state.hostActionIDs)
		state.confirmDeleteHosts()
		if batch && state.modal != modalDeleteHost {
			state.hostsPanel.batchDelete = false
			state.showHostsPanelBatchResult(state.messages.DeleteHost, count, nil)
		}
	}
}

// deleteHostSecrets removes the secrets that belong to hosts: each host's own
// password, one-time code secret, login steps, login passwords and proxy password.
// Shared credentials are not owned by a host and stay in the keychain.
func (state *State) deleteHostSecrets(hosts []Host) error {
	vaultFile := state.secrets.vault
	if vaultFile == nil || vaultFile.Len() == 0 {
		return nil
	}
	if vaultFile.NeedsConversion() {
		return errors.New(state.messages.VaultNeedsConversion)
	}
	names, err := vaultFile.Names()
	if err != nil {
		return errors.New(state.hostPasswordSaveError(err))
	}
	var changes []vault.Change
	for _, host := range hosts {
		changes = append(changes,
			vault.Change{Name: hostSecretName(host.CatalogID, hostPasswordPart), Delete: true},
			vault.Change{Name: hostSecretName(host.CatalogID, hostPasswordClaimPart), Delete: true},
			vault.Change{Name: hostSecretName(host.CatalogID, hostOTPPart), Delete: true},
			vault.Change{Name: expectName(host), Delete: true},
			vault.Change{Name: hostLoginPasswordName(host), Delete: true})
		prefix := hostSecretName(host.CatalogID, "vnc-system-password:")
		// The passwords of the logins its tabs were asked for (askedUserPasswordPart).
		asked := hostSecretName(host.CatalogID, hostPasswordPart+":")
		for _, name := range names {
			if strings.HasPrefix(name, prefix) || strings.HasPrefix(name, asked) {
				changes = append(changes, vault.Change{Name: name, Delete: true})
			}
		}
		if host.Proxy != nil && host.Proxy.kind != sshconn.ProxyNone && host.Proxy.user != "" {
			changes = append(changes, vault.Change{Name: hostProxyPasswordSecret(host.CatalogID, host.Proxy), Delete: true})
		}
	}
	if len(changes) == 0 {
		return nil
	}
	if err := vaultFile.Apply(changes); err != nil {
		return errors.New(state.hostPasswordSaveError(err))
	}
	return nil
}

func (state *State) confirmDeleteHosts() {
	if !state.flushNoteDraft() {
		return
	}
	if message := state.hostReferenceError(state.hostActionIDs); message != "" {
		state.dialogError = message
		return
	}
	selected := make([]Host, 0, len(state.hostActionIDs))
	for _, host := range state.hosts {
		if containsHostID(state.hostActionIDs, host.ID) {
			selected = append(selected, host)
		}
	}
	if err := state.deleteHostSecrets(selected); err != nil {
		state.dialogError = err.Error()
		return
	}
	for _, host := range selected {
		state.unlinkNoteHost(host.CatalogID)
	}
	// The folders were the hosts' homes, not the hosts: deleting a host must
	// leave the folder behind so the next host can be put in it. Mark every
	// path the deleted hosts named, and its ancestors, as a folder the catalog
	// keeps even while it holds no host.
	state.retainHostGroups(state.hostActionIDs)
	var emptied []string
	if state.hostDeleteEmptyGroups {
		emptied = state.emptiedHostGroups(state.hostActionIDs)
	}
	// A jump route joins two catalog hosts. Deleting either end takes the route
	// with it, as the confirmation says, so no route is left naming a host that
	// no longer exists.
	state.removeProxyRoutesUsingHosts(state.hostActionIDs)
	count := len(state.hostActionIDs)
	kept := state.hosts[:0]
	for _, host := range state.hosts {
		if !containsHostID(state.hostActionIDs, host.ID) {
			kept = append(kept, host)
		}
	}
	clear(state.hosts[len(kept):])
	state.hosts = kept
	if len(emptied) > 0 {
		state.deleteEmptiedHostGroups(emptied)
	}
	state.hostSelections = state.hostSelections[:0]
	state.hostActionIDs = state.hostActionIDs[:0]
	state.hostDeleteEmptyGroups = false
	state.modal = modalNone
	state.dialogError = ""
	state.hostDataChanged()
	state.status = fmt.Sprintf(state.messages.HostDeletedFmt, count)
	state.save()
}

// retainHostGroups makes the folders named by the given hosts part of the
// catalog before the hosts leave it: a folder the user named by putting a host
// in it stays after the host is deleted, as an empty folder, until the user
// deletes the folder itself.
func (state *State) retainHostGroups(ids []uint32) {
	for _, id := range ids {
		host, ok := state.hostByID(id)
		if !ok {
			continue
		}
		for path := strings.TrimSpace(host.Group); path != ""; path = hostGroupParent(path) {
			if index := state.hostGroupIndex(path); index >= 0 {
				state.hostGroups[index].Explicit = true
			}
		}
	}
}

// hostDeleteEmptyGroupsLabel names the groups the pending deletion would leave
// empty, for the delete dialog's checkbox, or returns "" when none would.
func (state *State) hostDeleteEmptyGroupsLabel() string {
	groups := state.emptiedHostGroups(state.hostActionIDs)
	if len(groups) == 0 {
		return ""
	}
	return fmt.Sprintf(state.messages.DeleteHostEmptyGroupsFmt, strings.Join(groups, state.messages.SettingsStartupJoiner))
}

// emptiedHostGroups lists the folders deleting ids would leave without a host.
// Only the outermost folders that become empty are returned: removing one takes
// its subtree with it, and folders that were already empty are not offered. The
// unnamed bucket is never a folder the deletion removes.
func (state *State) emptiedHostGroups(ids []uint32) []string {
	deleted := make(map[uint32]bool, len(ids))
	for _, id := range ids {
		deleted[id] = true
	}
	emptied := make([]string, 0, len(state.hostGroups))
	for _, group := range state.hostGroups {
		if hostGroupIsBucket(group.Name) {
			continue
		}
		had, remaining := false, false
		for index := range state.hosts {
			host := &state.hosts[index]
			if !hostGroupWithin(strings.TrimSpace(host.Group), group.Name) {
				continue
			}
			if !deleted[host.ID] {
				remaining = true
				break
			}
			had = true
		}
		if had && !remaining {
			emptied = append(emptied, group.Name)
		}
	}
	roots := make([]string, 0, len(emptied))
	for _, path := range emptied {
		covered := false
		for _, root := range roots {
			if hostGroupWithin(path, root) {
				covered = true
				break
			}
		}
		if !covered {
			roots = append(roots, path)
		}
	}
	return roots
}

// deleteEmptiedHostGroups removes the folders, and their subtrees, that the
// chosen host deletion left empty, and lets notes forget the deleted group tags.
func (state *State) deleteEmptiedHostGroups(paths []string) {
	for _, path := range paths {
		kept := state.hostGroups[:0]
		for _, group := range state.hostGroups {
			if !hostGroupWithin(group.Name, path) {
				kept = append(kept, group)
			}
		}
		clear(state.hostGroups[len(kept):])
		state.hostGroups = kept
		if state.hostFilterOn && hostGroupWithin(state.hostFilter, path) {
			state.hostFilterOn = false
		}
		state.queueNoteGroupChange(path, "", true)
	}
}

func containsHostID(ids []uint32, id uint32) bool {
	for _, candidate := range ids {
		if candidate == id {
			return true
		}
	}
	return false
}

func (state *State) clickMoveHostGroupDialog(id gfx.ID) {
	if state.groupActions.op == hostGroupRelocate {
		switch {
		case id == hitMoveGroupField:
			state.groupActions.parentOpen = !state.groupActions.parentOpen
			return
		case id == hitGroupParentDismiss:
			state.groupActions.parentOpen = false
			return
		case id == hitGroupParentRoot:
			state.hostGroupEditor = text.Editor{}
			state.groupActions.parentOpen = false
			return
		case id.Scope() == hitGroupParentItems:
			index := item(id)
			if index >= 0 && index < len(state.hostGroups) {
				state.hostGroupEditor = text.Editor{}
				state.hostGroupEditor.Insert(state.hostGroups[index].Name)
			}
			state.groupActions.parentOpen = false
			return
		}
	}
	switch id {
	case hitMoveGroupDismiss, hitMoveGroupClose, hitMoveGroupCancel:
		state.modal = modalNone
		state.dialogError = ""
	case hitGroupDeleteParent, hitGroupDeleteUngroup:
		// The two choices move the hosts to different groups, so a reason that
		// named one of them no longer applies to the other: drop it on the switch.
		state.dialogError = ""
	case hitMoveGroupSubmit:
		group := strings.TrimSpace(state.hostGroupEditor.String())
		switch state.groupActions.op {
		case hostGroupRelocate:
			if !state.moveHostGroup(state.groupActions.path, group) {
				return
			}
		case hostGroupDelete:
			if !state.deleteHostGroup(state.groupActions.path, state.groupActions.ungroup) {
				return
			}
		case hostGroupRename:
			if !state.renameHostGroup(state.groupActions.path, group) {
				return
			}
		case hostGroupCreateChild:
			if !state.createHostChildGroup(state.groupActions.path, group) {
				return
			}
		case hostGroupCreateRoot:
			if !state.createHostRootGroup(group) {
				return
			}
		default:
			if group == "" {
				state.dialogError = state.messages.ErrGroupRequired
				return
			}
			if !validHostGroup(group) {
				state.dialogError = state.messages.ErrHostGroupInvalid
				return
			}
			copying := state.hostGroupCopy
			applied, err := state.applyHostGroup(group)
			if err != nil {
				state.dialogError = fmt.Sprintf(state.messages.HostEditSaveFailedFmt, err)
				return
			}
			if !applied {
				if copying {
					// A copy takes a fresh name, so a refusal is not the address
					// the move would repeat: close as a copy that made nothing.
					state.modal = modalNone
					state.dialogError = ""
					return
				}
				state.dialogError = state.messages.ErrAddressTaken
				return
			}
		}
		state.modal = modalNone
		state.dialogError = ""
	}
}

// applyHostGroup files the selected hosts under group and reports whether it did:
// a refusal or a failed save leaves every one of them where it was.
func (state *State) applyHostGroup(group string) (bool, error) {
	// Store the group the way a reload will read it back, so a name typed with
	// spaces around the separators does not move to a second group on restart.
	group = normalizeHostGroupPath(group)
	batch := state.hostsPanel.batchGroupAction
	if state.hostGroupCopy {
		state.hostGroupCopy = false
		if batch {
			return state.copyHostsPanelBatch(group), nil
		}
		return state.copyHostsToGroup(state.hostActionIDs, group), nil
	}
	// The hosts move together, so the move is checked before any of it is made:
	// a host the group already holds, or one that repeats another host on its way
	// in, would be folded away on the next start. Checking first also keeps the
	// result the same whichever order the hosts were selected in.
	var moving, incoming []int
	for index := range state.hosts {
		if !containsHostID(state.hostActionIDs, state.hosts[index].ID) {
			continue
		}
		moving = append(moving, index)
		if !sameHostGroupPath(state.hosts[index], group) {
			incoming = append(incoming, index)
		}
	}
	if _, repeat := groupMoveRepeat(state.hosts, incoming, group); repeat {
		state.status = state.messages.ErrAddressTaken
		if batch {
			state.showHostsPanelBatchResult(state.messages.MoveHostGroup, 0, state.hostsPanelBatchFailures(state.hostActionIDs, state.status))
		}
		return false, nil
	}
	if len(moving) == 0 {
		return true, nil
	}
	previous := make([]Host, len(moving))
	moved := make([]Host, len(moving))
	for i, index := range moving {
		previous[i] = state.hosts[index]
		state.hosts[index].Group = group
		moved[i] = state.hosts[index]
	}
	state.hostDataChanged()
	if err := state.saveWithResult(); err != nil {
		for i, updated := range moved {
			for index := range state.hosts {
				current := state.hosts[index]
				if current.ID == updated.ID && current.CatalogID == updated.CatalogID &&
					current.Group == updated.Group && sameHost(current, updated) {
					state.hosts[index].Group = previous[i].Group
					break
				}
			}
		}
		state.hostDataChanged()
		if batch {
			state.showHostsPanelBatchResult(
				state.messages.MoveHostGroup,
				0,
				state.hostsPanelBatchFailures(state.hostActionIDs, fmt.Sprintf(state.messages.HostEditSaveFailedFmt, err)),
			)
		}
		return false, err
	}
	label := group
	if label == "" {
		label = state.messages.HostGroupDefault
	}
	state.status = fmt.Sprintf(state.messages.HostMovedFmt, len(moving), label)
	if batch {
		state.hostsPanel.batchGroupAction = false
		state.showHostsPanelBatchResult(state.messages.MoveHostGroup, len(moving), nil)
	}
	return true, nil
}

func (state *State) applyHostGroupFromMenu(group string) {
	if _, err := state.applyHostGroup(group); err != nil {
		state.showActionFailure(state.messages.MoveHostGroup, err, state.messages.ActionFeedback.ChangeSaveFailed)
	}
}

func (state *State) hostDataChanged() {
	state.persist.catalog = savedCatalog{}
	state.indexHosts()
	state.reconcileDashboard()
	state.sshSyncMark()
	state.visible = nil
	state.workspaceViewCacheID = 0
	state.refreshHostGroups()
	state.refreshOpenHostPalette()
	state.pruneHostSelections()
	selected, ok := state.hostByID(state.selectedHostID)
	if !ok {
		state.selectedHostID = 0
	} else if !state.inHostFilter(selected) {
		// The host just made or moved is not in the group on show: show them all
		// rather than have it vanish.
		state.hostFilterOn = false
		state.rebuildHostTreeRows()
	}
	state.syncVisible()
}

func (state *State) pruneHostSelections() {
	kept := state.hostSelections[:0]
	for _, id := range state.hostSelections {
		if host, ok := state.hostByID(id); ok && state.matchesSearchScope(host) {
			kept = append(kept, id)
		}
	}
	state.hostSelections = kept
	state.refreshHostSelection()
}

func (state *State) hostManagementKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	handled := gfx.EventResult{Handled: true, Repaint: true}
	if event.Key == gfx.KeyF2 && event.Modifiers == 0 && !event.Repeat && !event.Release && state.modal == modalNone {
		host, ok := state.editableHostRow(event.Target)
		// The row menu also disables editing a checked host in a multiple selection.
		if ok && !(len(state.hostSelections) > 1 && state.hostSelected(host.ID)) {
			state.openEditHostID(host.ID)
			return handled, true
		}
	}
	if state.hostSort.enabled && state.activeSection == sectionHosts && state.modal == modalNone {
		move, result := state.hostSort.grid.Key(event)
		if result.Handled {
			if move.Valid() && state.applyHostSortMove(move) {
				state.hostRevealID = uint32(item(move.ID))
				state.save()
			}
			return result, true
		}
		if event.Key == gfx.KeyEscape && event.Modifiers == 0 && !event.Release && !event.Repeat {
			state.endHostSort()
			return handled, true
		}
	}
	if result, handled := state.hostRowReorderKey(event); handled {
		return result, true
	}
	if state.groupActions.open && event.Key == gfx.KeyEscape {
		state.groupActions.open = false
		return handled, true
	}
	if state.hostBlankMenu.open && event.Key == gfx.KeyEscape {
		state.hostBlankMenu.open = false
		return handled, true
	}
	if state.modal == modalDeleteHost {
		if event.Key == gfx.KeyEnter && event.Target == hitHostDeleteConfirm && !event.Repeat {
			state.confirmDeleteHosts()
			return handled, true
		}
		return gfx.EventResult{}, false
	}
	if state.modal == modalMoveHostGroup {
		if state.groupActions.parentOpen && event.Key == gfx.KeyEscape {
			state.groupActions.parentOpen = false
			return handled, true
		}
		editable := state.groupActions.op == hostGroupMoveHosts || state.groupActions.op == hostGroupRename || state.groupActions.op == hostGroupCreateChild
		if event.Key == gfx.KeyEnter && event.Modifiers == 0 && !event.Release && (editable && event.Target == hitMoveGroupField || event.Target == hitMoveGroupSubmit) {
			if _, composing := state.hostGroupEditor.Composition(); event.Repeat || editable && composing {
				return handled, true
			}
			state.clickMoveHostGroupDialog(hitMoveGroupSubmit)
			return handled, true
		}
		return gfx.EventResult{}, false
	}
	if result, ok := state.hostChipMenuKey(event); ok {
		return result, true
	}
	if state.hostFilterMenu && event.Key == gfx.KeyEscape {
		state.hostFilterMenu = false
		return handled, true
	}
	if state.activeSection != sectionHosts || state.modal != modalNone || event.Repeat {
		return gfx.EventResult{}, false
	}
	if event.Target == hitHostSideWidth {
		if result := state.hostSide.split.Key(event); result.Handled {
			if state.hostSide.split.Pos > 0 {
				state.hostSide.width = state.hostSide.split.Pos
			}
			state.save()
			return handled, true
		}
	}
	if event.Key == gfx.KeySpace && !event.Release && state.clickHostScopeSelection(event.Target) {
		return handled, true
	}
	hostID, checkbox := state.hostIDForSelectionHit(event.Target)
	if !checkbox {
		if host, ok := state.hostForRow(event.Target); ok {
			hostID = host.ID
		}
	}
	if hostID != 0 && event.Key == gfx.KeySpace {
		state.selectedHostID = hostID
		state.toggleHostSelection(hostID)
		return handled, true
	}
	if event.Key == gfx.KeyDelete && (hostID != 0 || len(state.hostSelections) > 0) {
		if hostID != 0 {
			state.selectedHostID = hostID
		}
		state.openDeleteHosts()
		return handled, true
	}
	return gfx.EventResult{}, false
}
