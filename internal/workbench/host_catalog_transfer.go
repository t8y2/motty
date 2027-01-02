package workbench

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"unicode"

	"github.com/vivaui/viva/app"
	"motty/internal/backup"
	"motty/internal/configstore"
	"motty/internal/sshconn"
	"motty/internal/vault"
)

const (
	hostCatalogEncryptedFormat  = "motty-host-catalog-encrypted"
	hostCatalogEncryptedVersion = 1
	// Older readers discard command profiles and look up proxy passwords by ID alone.
	hostCatalogProxyProfileVersion = 5
	// The two exports are saved under different names, so the files are told
	// apart on disk: only the encrypted one holds saved passwords.
	plainHostCatalogName     = "motty-hosts.json"
	encryptedHostCatalogName = "motty-hosts-encrypted.json"
)

type hostCatalogSecret struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type hostCatalogDocument struct {
	Format        string              `json:"format"`
	Version       int                 `json:"version"`
	Hosts         []savedHost         `json:"hosts"`
	Groups        []savedHostGroup    `json:"groups,omitempty"`
	Proxies       []savedProxy        `json:"proxies,omitempty"`
	Credentials   []savedCredential   `json:"credentials,omitempty"`
	ProxyProfiles []savedProxyProfile `json:"proxy_profiles,omitempty"`
	Secrets       []hostCatalogSecret `json:"secrets,omitempty"`
}

var errHostCatalogTooNew = errors.New("unsupported catalog version")

func (state *State) exportHostCatalog() {
	if state.appAccessBlocked() {
		return
	}
	hosts := state.exportedHosts()
	if len(hosts) == 0 && len(state.hostGroups) == 0 {
		return
	}
	m := state.messages
	state.openForm(formDialog{
		title:       m.HostCatalogExportTitle,
		description: m.HostCatalogExportDescription,
		submit:      m.HostCatalogExportEncrypted,
		backLabel:   m.HostCatalogExportPlain,
		back:        func(state *State, _ *formDialog) { state.exportPlainHostCatalog() },
		run:         (*State).runExportEncryptedHostCatalog,
	},
		formField{label: m.HostCatalogExportPassword, placeholder: m.HostCatalogExportPasswordPlaceholder, secure: true},
		formField{label: m.Tools.BackupPasswordConfirm, secure: true},
	)
}

func (state *State) runExportEncryptedHostCatalog(form *formDialog) string {
	m := state.messages
	password := form.value(0)
	switch {
	case password == "":
		return m.HostCatalogErrPasswordEmpty
	case len(password) < backup.MinPasswordLength:
		return m.Tools.BackupErrPasswordShort
	case password != form.value(1):
		return m.Tools.BackupErrPasswordMismatch
	}
	hosts := state.exportedHosts()
	if len(hosts) == 0 && len(state.hostGroups) == 0 {
		return ""
	}
	if opened := state.secrets.vault; opened != nil && opened.NeedsConversion() {
		return m.Tools.BackupErrVault
	}
	document, err := state.buildHostCatalogDocument(hosts, true)
	if err != nil {
		return state.hostPasswordSaveError(err)
	}
	plain, err := json.Marshal(document)
	if err != nil {
		return fmt.Sprintf(m.HostCatalogExportFailedFmt, err)
	}
	sealed, err := backup.SealEnvelope(hostCatalogEncryptedFormat, hostCatalogEncryptedVersion, plain, password)
	clear(plain)
	if err != nil {
		return state.backupErrorText(err)
	}
	state.writeExportedHostCatalog(sealed, len(document.Hosts), state.hostCatalogExportFile(encryptedHostCatalogName))
	return ""
}

func (state *State) exportPlainHostCatalog() {
	hosts := state.exportedHosts()
	if len(hosts) == 0 && len(state.hostGroups) == 0 {
		return
	}
	document, err := state.buildHostCatalogDocument(hosts, false)
	if err != nil {
		state.showFileSaveFailure(state.messages.ExportHosts, err)
		return
	}
	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		state.showFileSaveFailure(state.messages.ExportHosts, err)
		return
	}
	data = append(data, '\n')
	state.writeExportedHostCatalog(data, len(document.Hosts), state.hostCatalogExportFile(plainHostCatalogName))
}

// hostExportFile is how an exported host file is saved: the picker's title, the
// name it offers, and the extension and filter it accepts.
type hostExportFile struct {
	title         string
	suggestedName string
	extension     string
	filterName    string
	filterPattern string
}

// hostCatalogExportFile is the JSON catalog's way of saving, under name.
func (state *State) hostCatalogExportFile(name string) hostExportFile {
	return hostExportFile{
		title:         state.messages.ExportHosts,
		suggestedName: name,
		extension:     "json",
		filterName:    state.noteText("Motty host catalog", "Motty 主机目录", "Каталог хостов Motty"),
		filterPattern: "*.json",
	}
}

// writeExportedHostCatalog asks where to save an export and writes it there
// privately.
func (state *State) writeExportedHostCatalog(data []byte, count int, file hostExportFile) {
	state.saveFileContent(app.SaveFileOptions{
		Title:            file.title,
		SuggestedName:    file.suggestedName,
		DefaultExtension: file.extension,
		Filters:          []app.FileFilter{{Name: file.filterName, Pattern: file.filterPattern}},
	}, data, func(name string, err error) {
		if err != nil {
			state.showFileSaveFailure(file.title, err)
			return
		}
		if name == "" {
			return
		}
		state.status = fmt.Sprintf(state.messages.HostCatalogExportedFmt, count, name)
	})
}

func (state *State) buildHostCatalogDocument(hosts []Host, includeSecrets bool) (hostCatalogDocument, error) {
	document := hostCatalogDocument{
		Format:  hostCatalogFormat,
		Version: hostCatalogSchemaVersion,
		Hosts:   make([]savedHost, 0, len(hosts)),
		Groups:  make([]savedHostGroup, 0, len(state.hostGroups)),
	}
	for _, host := range hosts {
		document.Hosts = append(document.Hosts, savedHostFromHost(host))
	}
	for _, group := range state.hostGroups {
		if len(state.hostSelections) == 0 || catalogContainsGroup(hosts, group.Name) {
			document.Groups = append(document.Groups, savedHostGroup{Name: group.Name, Collapsed: !group.Expanded, Explicit: group.Explicit, Pinned: group.Pinned, Order: group.Order, HostGap: group.HostGap})
		}
	}
	document.Proxies = state.exportedCatalogProxies(hosts)
	if !includeSecrets {
		return document, nil
	}
	var err error
	document.Credentials, document.ProxyProfiles, document.Secrets, err = state.collectExportedHostSecrets(hosts)
	if err != nil {
		return hostCatalogDocument{}, err
	}
	for _, profile := range document.ProxyProfiles {
		if profile.Kind == proxyKindString(sshconn.ProxyCommand) || profile.User != "" {
			document.Version = hostCatalogProxyProfileVersion
			break
		}
	}
	return document, nil
}

func (state *State) collectExportedHostSecrets(hosts []Host) ([]savedCredential, []savedProxyProfile, []hostCatalogSecret, error) {
	var byName map[string]string
	if opened := state.secrets.vault; opened != nil && opened.Len() > 0 {
		exported, err := opened.Export()
		if err != nil {
			return nil, nil, nil, err
		}
		byName = make(map[string]string, len(exported))
		for _, entry := range exported {
			if !entry.Deleted {
				byName[entry.Name] = entry.Value
			}
		}
	}

	var credentials []savedCredential
	seenCredentials := make(map[string]bool)
	var proxyProfiles []savedProxyProfile
	seenProfiles := make(map[string]bool)
	secrets := make(map[string]string)

	for _, host := range hosts {
		if host.CatalogID != "" && len(byName) > 0 {
			hostPrefix := "host:" + host.CatalogID + ":"
			proxyPrefix := hostProxyPasswordPrefix + host.CatalogID + ":"
			for name, value := range byName {
				if strings.HasPrefix(name, hostPrefix) || strings.HasPrefix(name, proxyPrefix) {
					secrets[name] = value
				}
			}
		}
		if host.Credential != "" && !seenCredentials[host.Credential] {
			if cred, ok := state.credentialByID(host.Credential); ok {
				seenCredentials[cred.ID] = true
				credentials = append(credentials, cred.saved())
				if !cred.usesKey() {
					if value, has := byName[credentialSecretName(cred.ID)]; has {
						secrets[credentialSecretName(cred.ID)] = value
					}
				}
			}
		}
		if host.ProxyProfile != "" && !seenProfiles[host.ProxyProfile] {
			if profile, ok := state.proxyProfileByID(host.ProxyProfile); ok {
				seenProfiles[profile.ID] = true
				proxyProfiles = append(proxyProfiles, savedProxyProfile{
					ID: profile.ID, Name: profile.Name, Kind: proxyKindString(profile.Kind),
					Address: profile.Address, User: profile.User,
				})
				key := profile.passwordSecretName()
				if value, has := byName[key]; key != "" && has {
					secrets[key] = value
				}
			}
		}
	}

	var secretList []hostCatalogSecret
	if len(secrets) > 0 {
		secretList = make([]hostCatalogSecret, 0, len(secrets))
		for name, value := range secrets {
			secretList = append(secretList, hostCatalogSecret{Name: name, Value: value})
		}
		sort.Slice(secretList, func(i, j int) bool { return secretList[i].Name < secretList[j].Name })
	}
	return credentials, proxyProfiles, secretList, nil
}

func (state *State) exportedCatalogProxies(hosts []Host) []savedProxy {
	if len(state.proxies) == 0 || len(hosts) == 0 {
		return nil
	}
	exported := make(map[uint32]Host, len(hosts))
	for _, host := range hosts {
		exported[host.ID] = host
	}
	var proxies []savedProxy
	for _, route := range state.proxies {
		target, targetOK := exported[route.TargetID]
		jump, jumpOK := exported[route.JumpID]
		if !targetOK || !jumpOK {
			continue
		}
		// Route IDs are window-local numbers, so exports omit ID and imports
		// assign fresh numbers that cannot collide with existing routes.
		proxies = append(proxies, savedProxy{
			TargetID: target.CatalogID, JumpID: jump.CatalogID,
			TargetAddress: target.Address, TargetUser: target.User, TargetPort: target.Port,
			JumpAddress: jump.Address, JumpUser: jump.User, JumpPort: jump.Port,
			Stopped: route.Stopped, ViaShell: route.ViaShell, RelayCommand: route.Relay,
		})
	}
	return proxies
}

func (state *State) exportedHosts() []Host {
	if len(state.hostSelections) == 0 {
		return state.hosts
	}
	hosts := make([]Host, 0, len(state.hostSelections))
	for _, host := range state.hosts {
		if state.hostSelected(host.ID) {
			hosts = append(hosts, host)
		}
	}
	return hosts
}

func savedHostFromHost(host Host) savedHost {
	return savedHost{
		ID: host.CatalogID, Label: host.Label, Group: host.Group,
		Tags: splitHostTags(host), Notes: host.Notes, Icon: host.Icon.String(), Color: host.Color,
		Address: host.Address, User: host.User, Port: host.Port, System: host.System.String(),
		WakeMAC: host.WakeMAC, WakeTarget: host.WakeTarget,
		savedTransport: host.transport(),
	}
}

func catalogContainsGroup(hosts []Host, name string) bool {
	for _, host := range hosts {
		if hostGroupWithin(strings.TrimSpace(host.Group), name) {
			return true
		}
	}
	return false
}

func (state *State) importHostCatalog() {
	title := state.messages.HostCatalogPickerTitle
	state.pickFileContentLimited(app.OpenFileOptions{
		Title:           title,
		ShowHiddenFiles: true,
		Filters:         []app.FileFilter{{Name: state.noteText("Motty host catalog", "Motty 主机目录", "Каталог хостов Motty"), Pattern: "*.json"}},
	}, backup.MaxSize+1<<16, func(_ string, data []byte, tooLarge bool, err error) {
		switch {
		case errors.Is(err, app.ErrCanceled):
			return
		case tooLarge:
			state.showFileReadFailure(title, backup.ErrTooLarge, state.messages.ActionFeedback.BackupTooLarge)
			return
		case isPickedFileReadError(err):
			state.showFileReadFailure(title, err, state.messages.ActionFeedback.ImportHostCatalogFailed)
			return
		case err != nil:
			state.showActionFailure(title, err, state.messages.ActionFeedback.FilePickerFailed)
			return
		}
		state.importHostCatalogData(data)
	})
}

// importHostCatalogData imports a catalog whose bytes are already at hand.
func (state *State) importHostCatalogData(data []byte) {
	if encrypted, err := isEncryptedHostCatalog(data); err != nil {
		detail := state.messages.ActionFeedback.ImportHostCatalogFailed
		if errors.Is(err, errHostCatalogTooNew) {
			detail = state.messages.ActionFeedback.ImportUpdateRequired
		}
		state.showFileReadFailure(state.messages.HostCatalogPickerTitle, err, detail)
		return
	} else if encrypted {
		state.promptEncryptedHostCatalogImport(data)
		return
	}
	document, err := parsePlainHostCatalog(data)
	if err != nil {
		detail := state.messages.ActionFeedback.ImportHostCatalogFailed
		if errors.Is(err, errHostCatalogTooNew) {
			detail = state.messages.ActionFeedback.ImportUpdateRequired
		}
		state.showFileReadFailure(state.messages.HostCatalogPickerTitle, err, detail)
		return
	}
	imported, err := state.readPlainHostCatalogImport(document, data)
	if err != nil {
		state.showFileReadFailure(state.messages.HostCatalogPickerTitle, err, state.messages.ActionFeedback.ImportHostCatalogFailed)
		return
	}
	if imported.passwords == 0 {
		state.commitPlainHostCatalog(imported.document)
		return
	}
	m := state.messages
	state.openForm(formDialog{
		title:       m.Tools.ImportPasswordPreviewTitle,
		description: fmt.Sprintf(m.HostCatalogPasswordsFmt, imported.passwords),
		submit:      m.Tools.ImportSavePasswords,
		backLabel:   m.Tools.ImportConnectionsOnly,
		cancel: func(*State) {
			clear(imported.hostPasswords)
		},
		back: func(state *State, _ *formDialog) {
			clear(imported.hostPasswords)
			state.commitPlainHostCatalogImport(imported, false)
		},
		run: func(state *State, _ *formDialog) string {
			failure := state.commitPlainHostCatalogImport(imported, true)
			if failure == "" {
				clear(imported.hostPasswords)
			}
			return failure
		},
	})
}

// hostCatalogPlainImport is a parsed plain catalog whose host entries may
// carry a plaintext password field, waiting for the user to say whether those
// passwords are saved with the hosts.
type hostCatalogPlainImport struct {
	document      hostCatalogDocument
	hostPasswords []string
	passwords     int
}

// readPlainHostCatalogImport reads the plaintext password each host entry may
// carry so it can be saved to the vault when the user chooses to. Other
// document-level secret fields are still dropped: a plain catalog is not a
// backup.
func (state *State) readPlainHostCatalogImport(document hostCatalogDocument, data []byte) (hostCatalogPlainImport, error) {
	document.Credentials = nil
	document.ProxyProfiles = nil
	document.Secrets = nil
	// A saved host never keeps a plaintext password, so read the fields from
	// the file's host objects rather than from savedHost.
	var raw struct {
		Hosts []struct {
			Password string `json:"password"`
		} `json:"hosts"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return hostCatalogPlainImport{}, err
	}
	imported := hostCatalogPlainImport{document: document}
	for index, entry := range document.Hosts {
		if index >= len(raw.Hosts) {
			break
		}
		password := raw.Hosts[index].Password
		if strings.TrimSpace(password) == "" {
			continue
		}
		host, ok := state.hostFromCatalogEntry(entry)
		if !ok {
			continue
		}
		if _, keeps := hostPasswordSecretName(host); !keeps {
			continue
		}
		if imported.hostPasswords == nil {
			imported.hostPasswords = make([]string, len(document.Hosts))
		}
		imported.hostPasswords[index] = password
		imported.passwords++
	}
	return imported, nil
}

// commitPlainHostCatalogImport adds a parsed plain catalog and saves the
// plaintext passwords it carried when the user chose to. The form's error line
// takes the reason a save failed.
func (state *State) commitPlainHostCatalogImport(imported hostCatalogPlainImport, savePasswords bool) string {
	if !savePasswords {
		state.commitPlainHostCatalog(imported.document)
		return ""
	}
	added, duplicates, err := state.applyCatalogDocument(imported.document, true, imported.hostPasswords)
	if err != nil {
		return state.hostPasswordSaveError(err)
	}
	state.status = fmt.Sprintf(state.messages.HostCatalogImportedFmt, added, duplicates)
	return ""
}

// commitPlainHostCatalog adds a parsed plain catalog's hosts and saves.
func (state *State) commitPlainHostCatalog(document hostCatalogDocument) (added, duplicates int) {
	added, duplicates = state.applyHostCatalog(document)
	state.status = fmt.Sprintf(state.messages.HostCatalogImportedFmt, added, duplicates)
	if added > 0 || len(document.Groups) > 0 {
		state.save()
	}
	return added, duplicates
}

func (state *State) promptEncryptedHostCatalogImport(data []byte) {
	m := state.messages
	state.openForm(formDialog{
		title:       m.HostCatalogImportPasswordTitle,
		description: m.HostCatalogImportPasswordDescription,
		submit:      m.HostCatalogImportUnlock,
		run: func(state *State, form *formDialog) string {
			password := form.value(0)
			if password == "" {
				return m.Tools.BackupErrWrong
			}
			plain, err := backup.OpenEnvelope(hostCatalogEncryptedFormat, hostCatalogEncryptedVersion, data, password)
			if err != nil {
				if errors.Is(err, backup.ErrTooNew) {
					return m.Tools.BackupErrTooNew
				}
				if errors.Is(err, backup.ErrNotBackup) {
					return m.ActionFeedback.ImportHostCatalogFailed
				}
				return m.Tools.BackupErrWrong
			}
			document, err := parseHostCatalogDocument(plain)
			clear(plain)
			if err != nil {
				if errors.Is(err, errHostCatalogTooNew) {
					return m.Tools.BackupErrTooNew
				}
				return m.ActionFeedback.ImportHostCatalogFailed
			}
			added, duplicates, err := state.applyHostCatalogWithSecrets(document)
			if err != nil {
				if errors.Is(err, vault.ErrNeedsConversion) {
					return m.Tools.BackupErrVault
				}
				return state.hostPasswordSaveError(err)
			}
			state.status = fmt.Sprintf(m.HostCatalogImportedFmt, added, duplicates)
			return ""
		},
	}, formField{label: m.HostCatalogExportPassword, secure: true})
}

func isEncryptedHostCatalog(data []byte) (bool, error) {
	var header struct {
		Format  string `json:"format"`
		Version int    `json:"version"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return false, err
	}
	if header.Format != hostCatalogEncryptedFormat {
		return false, nil
	}
	if header.Version > hostCatalogEncryptedVersion {
		return false, fmt.Errorf("%w %d", errHostCatalogTooNew, header.Version)
	}
	if header.Version < 1 {
		return false, fmt.Errorf("unsupported catalog version %d", header.Version)
	}
	return true, nil
}

func readHostCatalog(path string) (hostCatalogDocument, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return hostCatalogDocument{}, err
	}
	return parsePlainHostCatalog(data)
}

func parsePlainHostCatalog(data []byte) (hostCatalogDocument, error) {
	document, err := parseHostCatalogDocument(data)
	if err != nil {
		return hostCatalogDocument{}, err
	}
	// Plain unencrypted catalog files never carry secrets.
	document.Credentials = nil
	document.ProxyProfiles = nil
	document.Secrets = nil
	return document, nil
}

func parseHostCatalogDocument(data []byte) (hostCatalogDocument, error) {
	var document hostCatalogDocument
	if err := json.Unmarshal(data, &document); err != nil {
		return hostCatalogDocument{}, err
	}
	if document.Format != hostCatalogFormat {
		return hostCatalogDocument{}, fmt.Errorf("unsupported format %q", document.Format)
	}
	if document.Version > hostCatalogProxyProfileVersion {
		return hostCatalogDocument{}, fmt.Errorf("%w %d", errHostCatalogTooNew, document.Version)
	}
	if document.Version < 1 {
		return hostCatalogDocument{}, fmt.Errorf("unsupported catalog version %d", document.Version)
	}
	return document, nil
}

func (state *State) applyHostCatalog(document hostCatalogDocument) (added, duplicates int) {
	added, duplicates, _ = state.applyCatalogDocument(document, false, nil)
	return added, duplicates
}

func (state *State) applyHostCatalogWithSecrets(document hostCatalogDocument) (added, duplicates int, err error) {
	return state.applyCatalogDocument(document, true, nil)
}

func (state *State) applyCatalogDocument(document hostCatalogDocument, withSecrets bool, hostPasswords []string) (added, duplicates int, err error) {
	hasSecrets := len(document.Secrets) > 0
	if !hasSecrets {
		for _, password := range hostPasswords {
			if password != "" {
				hasSecrets = true
				break
			}
		}
	}
	if withSecrets && hasSecrets {
		if state.secrets.vault == nil {
			return 0, 0, vault.ErrUnavailable
		}
		if state.secrets.vault.NeedsConversion() {
			return 0, 0, vault.ErrNeedsConversion
		}
		// Drain pending saves before staging changes: their notifications may read the vault.
		state.settleSaves()
	}

	prevHosts := append([]Host(nil), state.hosts...)
	prevGroups := append([]hostGroup(nil), state.hostGroups...)
	prevProxies := append([]proxyRecord(nil), state.proxies...)
	prevCredentials := append([]credential(nil), state.credentials...)
	prevProxyProfiles := append([]proxyProfile(nil), state.proxyProfiles...)
	prevNextHostID := state.nextHostID
	prevSelectedHostID := state.selectedHostID
	prevNextProxyID := state.nextProxyID
	prevSelectedProxyID := state.selectedProxyID
	restoreSnapshot := func() {
		state.hosts = prevHosts
		state.hostGroups = prevGroups
		state.proxies = prevProxies
		state.credentials = prevCredentials
		state.proxyProfiles = prevProxyProfiles
		state.nextHostID = prevNextHostID
		state.selectedHostID = prevSelectedHostID
		state.nextProxyID = prevNextProxyID
		state.selectedProxyID = prevSelectedProxyID
		state.hostDataChanged()
		state.refreshProxies()
	}

	usedIDs := make(map[string]struct{}, len(state.hosts)+len(document.Hosts))
	for _, host := range state.hosts {
		if host.CatalogID != "" {
			usedIDs[host.CatalogID] = struct{}{}
		}
	}
	for _, group := range document.Groups {
		name := normalizeHostGroupPath(group.Name)
		if index := state.hostGroupIndex(name); index >= 0 {
			state.hostGroups[index].Explicit = state.hostGroups[index].Explicit || group.Explicit
		} else {
			state.hostGroups = append(state.hostGroups, hostGroup{Name: name, Expanded: !group.Collapsed, Explicit: group.Explicit, Pinned: group.Pinned, Order: max(0, group.Order), HostGap: max(0, group.HostGap)})
		}
	}

	var hostSecrets map[string][]hostCatalogSecret
	var sharedSecrets map[string]string
	if withSecrets && len(document.Secrets) > 0 {
		hostSecrets, sharedSecrets = indexCatalogSecrets(document.Secrets)
	}

	var vaultChanges []vault.Change
	var addedCredentials, addedProfiles []string
	var addedHosts []Host
	seenEntryIDs := make(map[string]int, len(document.Hosts))
	addedByEntryID := make(map[string]uint32, len(document.Hosts))
	dupJumpByEntryID := make(map[string]uint32)
	for index, entry := range document.Hosts {
		host, ok := state.hostFromCatalogEntry(entry)
		if !ok {
			continue
		}
		if entry.ID != "" {
			seenEntryIDs[entry.ID]++
		}
		if dupIdx := state.hostIndexSame(host); dupIdx >= 0 {
			if entry.ID != "" {
				dupJumpByEntryID[entry.ID] = state.hosts[dupIdx].ID
			}
			duplicates++
			continue
		}
		host.ID = state.nextHostID
		state.nextHostID++
		host.CatalogID = uniqueCatalogID(host.CatalogID, host, usedIDs)
		state.hosts = append(state.hosts, host)
		addedHosts = append(addedHosts, host)
		if entry.ID != "" {
			addedByEntryID[entry.ID] = host.ID
		}
		state.selectedHostID = host.ID
		added++

		if withSecrets {
			if entry.ID != "" {
				for _, secret := range hostSecrets[entry.ID] {
					vaultChanges = append(vaultChanges, vault.Change{
						Name:  remapHostCatalogSecretName(secret.Name, entry.ID, host.CatalogID),
						Value: secret.Value,
					})
				}
			}
			if index < len(hostPasswords) && hostPasswords[index] != "" {
				if name, keeps := hostPasswordSecretName(host); keeps {
					vaultChanges = append(vaultChanges, vault.Change{
						Name:  name,
						Value: hostPasswords[index],
					})
				}
			}
			if host.Credential != "" {
				addedCredentials = append(addedCredentials, host.Credential)
			}
			if host.ProxyProfile != "" {
				addedProfiles = append(addedProfiles, host.ProxyProfile)
			}
		}
	}
	for id, count := range seenEntryIDs {
		if count > 1 {
			delete(addedByEntryID, id)
			delete(dupJumpByEntryID, id)
		}
	}

	var extraMetadata bool
	if withSecrets && added > 0 {
		for _, entry := range decodeCredentials(document.Credentials) {
			if !containsString(addedCredentials, entry.ID) {
				continue
			}
			_, exists := state.credentialByID(entry.ID)
			if !exists && len(state.credentials) < maxCredentials {
				state.credentials = append(state.credentials, entry)
				extraMetadata = true
				exists = true
			}
			if exists {
				if value, ok := sharedSecrets[credentialSecretName(entry.ID)]; ok {
					vaultChanges = append(vaultChanges, vault.Change{Name: credentialSecretName(entry.ID), Value: value})
				}
			}
		}
		for _, entry := range decodeProxyProfiles(document.ProxyProfiles) {
			if !containsString(addedProfiles, entry.ID) {
				continue
			}
			current, exists := state.proxyProfileByID(entry.ID)
			if !exists {
				if len(state.proxyProfiles) >= maxProxyProfiles {
					continue
				}
				state.proxyProfiles = append(state.proxyProfiles, entry)
				extraMetadata = true
				current = entry
			}
			key := entry.passwordSecretName()
			if key == "" || current.passwordSecretName() != key {
				continue
			}
			if value, ok := sharedSecrets[key]; ok {
				vaultChanges = append(vaultChanges, vault.Change{Name: key, Value: value})
			}
			if document.Version < hostCatalogProxyProfileVersion {
				// A legacy catalog has no proof of the password's route. Keep
				// it under the old key for explicit confirmation on this device.
				old := legacyProxyProfileSecretName(entry.ID)
				if value, ok := sharedSecrets[old]; ok {
					vaultChanges = append(vaultChanges, vault.Change{Name: old, Value: value})
				}
			}
		}
	}

	addedProxies := state.appendCatalogProxies(document.Proxies, addedHosts, addedByEntryID, dupJumpByEntryID)
	if !withSecrets {
		if added > 0 || len(document.Groups) > 0 {
			state.hostDataChanged()
		}
		if addedProxies > 0 {
			state.refreshProxies()
		}
		return added, duplicates, nil
	}

	if added == 0 && len(document.Groups) == 0 && !extraMetadata && addedProxies == 0 {
		return added, duplicates, nil
	}
	state.hostDataChanged()
	if addedProxies > 0 {
		state.refreshProxies()
	}
	if len(vaultChanges) == 0 {
		if err := state.saveWithResult(); err != nil {
			restoreSnapshot()
			return 0, 0, err
		}
		return added, duplicates, nil
	}

	// A reload reads the vault. Defer both peer notifications and conflict
	// recovery until the transaction has committed or rolled back.
	before := *state.lastSaved()
	applied, err := state.secrets.vault.ApplyMissingWithCommit(vaultChanges, func(int) error {
		return state.saveWithResultWithoutRefresh()
	})
	if err != nil {
		restoreSnapshot()
		if errors.Is(err, configstore.ErrConflict) {
			err = errors.Join(err, state.refreshShared())
		}
		return 0, 0, err
	}
	fields := changedSavedFields(before, *state.lastSaved())
	state.configurationSaved(fields, len(fields) > 0 || applied > 0, true)
	state.sshSyncFlush()
	return added, duplicates, nil
}

func (state *State) appendCatalogProxies(saved []savedProxy, addedHosts []Host, addedByEntryID, dupJumpByEntryID map[string]uint32) int {
	if len(saved) == 0 || len(addedHosts) == 0 {
		return 0
	}
	addedCatalog := hostCatalog{hosts: addedHosts, credentials: state.credentials}
	state.nextProxyID = max(state.nextProxyID, highestProxyNumber(state.proxies))
	added := 0
	for _, entry := range saved {
		var (
			target   Host
			targetOK bool
		)
		// Only attach routes to hosts added by this import so importing a
		// catalog never silently reroutes an existing host.
		if entry.TargetID != "" {
			if id, ok := addedByEntryID[entry.TargetID]; ok {
				target, targetOK = addedCatalog.hostByID(id)
				targetOK = targetOK && target.isRouteTarget()
			}
		} else {
			target, targetOK = addedCatalog.hostByDestination(entry.TargetAddress, entry.TargetUser, entry.TargetPort, Host.isRouteTarget)
		}
		if !targetOK {
			continue
		}
		var (
			jump   Host
			jumpOK bool
		)
		if entry.JumpID != "" {
			if id, ok := addedByEntryID[entry.JumpID]; ok {
				jump, jumpOK = addedCatalog.hostByID(id)
			} else if id, ok := dupJumpByEntryID[entry.JumpID]; ok {
				jump, jumpOK = state.hostByID(id)
			}
			jumpOK = jumpOK && jump.isSSH()
		} else if candidate, ok := addedCatalog.hostByDestination(entry.JumpAddress, entry.JumpUser, entry.JumpPort, Host.isSSH); ok {
			jump, jumpOK = candidate, true
		} else {
			jump, jumpOK = state.hostByDestination(entry.JumpAddress, entry.JumpUser, entry.JumpPort, Host.isSSH)
		}
		if !jumpOK || target.ID == jump.ID || state.proxyTargetConfigured(target.ID) || state.proxyWouldCycle(target.ID, jump.ID) {
			continue
		}
		route := proxyRecord{ID: state.nextProxyID, TargetID: target.ID, JumpID: jump.ID, Stopped: entry.Stopped}
		state.nextProxyID++
		if entry.ViaShell {
			route.ViaShell = true
			if command := strings.TrimSpace(entry.RelayCommand); sshconn.CheckRelay(sshconn.Relay{Command: command}) == nil {
				route.Relay = command
			}
			// A shell relay command from an imported catalog runs on the jump
			// host (which may already be configured locally); keep it pending
			// local review and approval, matching imported ProxyCommand entries.
			route.RelayUnconfirmed = true
		}
		state.proxies = append(state.proxies, route)
		if state.selectedProxyID == 0 {
			state.selectedProxyID = route.ID
		}
		added++
	}
	return added
}

func indexCatalogSecrets(secrets []hostCatalogSecret) (byHost map[string][]hostCatalogSecret, shared map[string]string) {
	byHost = make(map[string][]hostCatalogSecret)
	shared = make(map[string]string)
	for _, entry := range secrets {
		switch {
		case strings.HasPrefix(entry.Name, "host:"):
			rest := strings.TrimPrefix(entry.Name, "host:")
			if id, _, ok := strings.Cut(rest, ":"); ok && id != "" {
				byHost[id] = append(byHost[id], entry)
			}
		case strings.HasPrefix(entry.Name, hostProxyPasswordPrefix):
			rest := strings.TrimPrefix(entry.Name, hostProxyPasswordPrefix)
			if id, _, ok := strings.Cut(rest, ":"); ok && id != "" {
				byHost[id] = append(byHost[id], entry)
			}
		case strings.HasPrefix(entry.Name, "credential:") || strings.HasPrefix(entry.Name, "proxy-profile:"):
			shared[entry.Name] = entry.Value
		}
	}
	return byHost, shared
}

func remapHostCatalogSecretName(name, oldID, newID string) string {
	if oldID == newID {
		return name
	}
	if rest, ok := strings.CutPrefix(name, "host:"+oldID+":"); ok {
		return "host:" + newID + ":" + rest
	}
	if rest, ok := strings.CutPrefix(name, hostProxyPasswordPrefix+oldID+":"); ok {
		return hostProxyPasswordPrefix + newID + ":" + rest
	}
	return name
}

func containsString(list []string, target string) bool {
	for _, value := range list {
		if value == target {
			return true
		}
	}
	return false
}

func (state *State) hostFromCatalogEntry(entry savedHost) (Host, bool) {
	entry.Label = strings.TrimSpace(entry.Label)
	entry.Address = strings.TrimSpace(entry.Address)
	entry.User = strings.TrimSpace(entry.User)
	var host Host
	if !host.applyTransport(entry.savedTransport) {
		return Host{}, false
	}
	// An imported host shares no folder or drive: a file from elsewhere must not hand
	// a directory of this computer to its server. The user sets it here.
	host.SharedFolder = ""
	host.SharedDrives = 0
	// Nor may it name one of this computer's snippets to be sent to its server.
	host.LoginSnippet = ""
	// A proxy command from an imported catalog would run locally on this
	// computer; keep it unconfirmed until the user reviews and saves it here.
	if host.Proxy != nil && host.Proxy.kind == sshconn.ProxyCommand {
		host.Proxy.unconfirmed = true
	}
	if entry.Label == "" || !validEndpoint(host.Protocol, entry.Address) || !validCatalogID(entry.ID) {
		return Host{}, false
	}
	icon, iconOK := parseHostIcon(entry.Icon)
	color, colorOK := normalizeHostColor(entry.Color)
	tags, tagsOK := normalizeHostTags(entry.Tags)
	wakeMAC, wakeTarget, wakeOK := normalizeHostWake(entry.WakeMAC, entry.WakeTarget)
	if !iconOK || !tagsOK || !colorOK || !wakeOK || !validHostNotes(entry.Notes) {
		return Host{}, false
	}
	host.CatalogID, host.Label, host.Group, host.Icon = entry.ID, entry.Label, strings.TrimSpace(entry.Group), icon
	host.Notes = normalizeHostNotes(entry.Notes)
	host.Color = color
	host.WakeMAC, host.WakeTarget = wakeMAC, wakeTarget
	host.Address, host.User, host.Port, host.System = entry.Address, entry.User, entry.Port, sshconn.ParseRemoteSystem(entry.System)
	if !validLocalHostEndpoint(host) {
		return Host{}, false
	}
	host.normalizeEndpoint()
	setHostTags(&host, tags)
	host.finish()
	return host, true
}

func validCatalogID(value string) bool {
	if value == "" {
		return true
	}
	if len(value) > 128 {
		return false
	}
	for _, character := range value {
		if unicode.IsControl(character) || unicode.IsSpace(character) {
			return false
		}
	}
	return true
}
