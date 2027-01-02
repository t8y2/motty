package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"motty/internal/ai/tools"
	"motty/internal/configstore"
)

// headlessHosts is the saved host catalog for a server that has no window: it
// reads the records at the configuration path and, under full access, changes
// them through the same encoder the application saves with. Every edit is a
// compare-and-swap against the records another process (a running window) may
// have changed: the store refuses a change built on an older read, and this
// reports that as a conflict instead of overwriting. It never starts a sync,
// watch or background work, and it never reads, writes or returns a secret:
// credential_id only names an existing saved shared credential.
type headlessHosts struct {
	path string

	mu    sync.Mutex
	store *configstore.Store
}

func newHeadlessHosts(statePath string) *headlessHosts {
	return &headlessHosts{path: statePath}
}

// writable opens the configuration store once, on the first edit.
func (h *headlessHosts) writable() (*configstore.Store, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.store != nil {
		return h.store, nil
	}
	store, err := configstore.OpenShared(h.path, configFormat)
	if err != nil {
		return nil, err
	}
	h.store = store
	return h.store, nil
}

// Close releases the writable store, if an edit opened one.
func (h *headlessHosts) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.store != nil {
		h.store.Close()
		h.store = nil
	}
}

// load reads the saved state. A writable read goes through the shared store so
// the edit that follows it holds the same base; a read-only one costs nothing
// and creates no file.
func (h *headlessHosts) load(writable bool) (savedState, *configBase, error) {
	return h.loadContext(context.Background(), writable)
}

func (h *headlessHosts) loadContext(ctx context.Context, writable bool) (savedState, *configBase, error) {
	if writable {
		store, err := h.writable()
		if err != nil {
			return savedState{}, nil, err
		}
		entries, local, err := store.Load()
		if err != nil {
			return savedState{}, nil, err
		}
		return joinState(entries, local[localKey])
	}
	entries, local, err := configstore.ReadOnlyContext(ctx, h.path, configFormat)
	if err != nil {
		return savedState{}, nil, err
	}
	return joinState(entries, local[localKey])
}

// Query reads the catalog: the hosts, the groups, or one host by id.
func (h *headlessHosts) Query(ctx context.Context, a tools.HostQueryArgs) (string, error) {
	saved, _, err := h.loadContext(ctx, false)
	if err != nil {
		return "", err
	}
	if a.Limit <= 0 {
		a.Limit = 50
	}
	switch a.Action {
	case "hosts":
		return hostListJSON(saved, a), nil
	case "groups":
		return hostGroupsJSON(saved, a), nil
	case "read":
		return hostReadJSON(saved, a), nil
	}
	return hostFailureJSON("validation_error", "unknown host_query action"), nil
}

// Edit applies one change and commits it. connected says whether this server has
// an open connection to a catalog host, which makes deleting it unsafe while a
// call may be using it.
func (h *headlessHosts) Edit(a tools.HostEditArgs, connected func(string) bool) (string, error) {
	store, err := h.writable()
	if err != nil {
		return "", err
	}
	entries, local, err := store.Load()
	if err != nil {
		return "", err
	}
	previous, base, err := joinState(entries, local[localKey])
	if err != nil {
		return "", err
	}
	saved := cloneCatalogState(previous)
	outcome := applyHostEdit(&saved, a, connected)
	if outcome.status != "saved" {
		return outcome.JSON(), nil
	}
	changes := changedSavedFields(previous, saved)
	if len(changes) == 0 {
		return outcome.JSON(), nil
	}
	if _, _, err := writeChangedFields(store, base, nil, changes); err != nil {
		if errors.Is(err, configstore.ErrConflict) {
			return hostFailureJSON("conflict", "the saved catalog changed while this edit was prepared; read it again and retry"), nil
		}
		return "", err
	}
	return outcome.JSON(), nil
}

// cloneCatalogState copies the lists an edit may change, so comparing the result
// with the state read shows exactly what this edit did and never aliases a slice
// still held by the base.
func cloneCatalogState(state savedState) savedState {
	clone := state
	clone.Hosts = slices.Clone(state.Hosts)
	clone.HostGroups = slices.Clone(state.HostGroups)
	clone.Proxies = slices.Clone(state.Proxies)
	clone.Credentials = slices.Clone(state.Credentials)
	clone.AgentHosts = slices.Clone(state.AgentHosts)
	clone.AgentFTPHosts = slices.Clone(state.AgentFTPHosts)
	return clone
}

// ---------------------------------------------------------------------------
// The edit

type hostEditOutcome struct {
	status  string
	message string
	hostID  string
}

func (o hostEditOutcome) JSON() string {
	if o.status == "saved" {
		raw, _ := json.Marshal(struct {
			Status string `json:"status"`
			HostID string `json:"host_id,omitempty"`
		}{"saved", o.hostID})
		return string(raw)
	}
	return hostFailureJSON(o.status, "%s", o.message)
}

func hostEditSaved(id string) hostEditOutcome { return hostEditOutcome{status: "saved", hostID: id} }

func hostEditFailure(status, format string, args ...any) hostEditOutcome {
	return hostEditOutcome{status: status, message: fmt.Sprintf(format, args...)}
}

func applyHostEdit(state *savedState, a tools.HostEditArgs, connected func(string) bool) hostEditOutcome {
	switch a.Action {
	case "create":
		return createSavedHost(state, a)
	case "update":
		return updateSavedHost(state, a)
	case "delete":
		return deleteSavedHost(state, a, connected)
	case "group_create":
		return createSavedHostGroup(state, a)
	case "group_rename":
		return renameSavedHostGroup(state, a)
	case "group_move":
		return moveSavedHostGroup(state, a)
	case "group_delete":
		return deleteSavedHostGroup(state, a)
	}
	return hostEditFailure("validation_error", "unknown host_edit action")
}

func createSavedHost(state *savedState, a tools.HostEditArgs) hostEditOutcome {
	protocol := "ssh"
	if a.Protocol != nil && *a.Protocol != "" {
		protocol = *a.Protocol
	}
	if a.TLS != nil && protocol != "spice" {
		return hostEditFailure("validation_error", "protocol %s does not use tls", protocol)
	}
	label := strings.TrimSpace(*a.Label)
	address := strings.TrimSpace(*a.Address)
	group := normalizeHostGroupPath(derefString(a.Group))
	if !validHostLabel(label) {
		return hostEditFailure("validation_error", "label is required and must have no control characters")
	}
	if !validImportedAddress(address) {
		return hostEditFailure("validation_error", "address must be non-empty with no spaces or control characters")
	}
	if protocol == "web" {
		if !validWebURL(address) {
			return hostEditFailure("validation_error", "address must be an http or https URL")
		}
		if derefString(a.User) != "" || a.Port != nil {
			return hostEditFailure("validation_error", "a web link has no user or port")
		}
	}
	if !validSavedHostGroup(group) {
		return hostEditFailure("validation_error", "group path is not valid: %s", group)
	}
	port := uint16(0)
	if a.Port != nil {
		port = uint16(*a.Port)
	}
	host := savedHost{
		ID: freshCatalogID(catalogIDs(state.Hosts)), Label: label, Group: group,
		Tags: cleanSavedTags(a.Tags), Notes: derefString(a.Notes),
		Address: address, User: strings.TrimSpace(derefString(a.User)), Port: port,
		savedTransport: savedTransport{Protocol: protocolRecordName(protocol), TLS: a.TLS != nil && *a.TLS},
	}
	credentialID := strings.TrimSpace(derefString(a.CredentialID))
	if credentialID != "" {
		if !protocolUsesCredential(protocol) {
			return hostEditFailure("validation_error", "protocol %s does not sign in with a saved credential", protocol)
		}
		entry, ok := catalogCredentialByID(state.Credentials, credentialID)
		if !ok {
			return hostEditFailure("not_found", "no saved credential has id %s", credentialID)
		}
		host.Credential = credentialID
		applyCredentialAuth(&host.savedTransport, entry)
	}
	if profileID := strings.TrimSpace(derefString(a.ProxyProfileID)); profileID != "" {
		if !catalogProxyProfileExists(state.ProxyProfiles, profileID) {
			return hostEditFailure("not_found", "no saved proxy profile has id %s", profileID)
		}
		host.ProxyProfile = profileID
	}
	if outcome := rejectDuplicateHost(state.Hosts, host, -1); outcome != nil {
		return *outcome
	}
	var jump *savedHost
	if jumpID := strings.TrimSpace(derefString(a.JumpHostID)); jumpID != "" {
		jumpHost, ok := catalogHostByID(state.Hosts, jumpID)
		if !ok {
			return hostEditFailure("not_found", "no saved host has id %s", jumpID)
		}
		if !hostIsSSH(jumpHost) {
			return hostEditFailure("validation_error", "jump host %s is not an SSH host", jumpID)
		}
		jump = &jumpHost
	}
	retainSavedHostGroups(state, host)
	state.Hosts = append(state.Hosts, host)
	if jump != nil {
		state.Proxies = append(state.Proxies, hostProxyRoute(host, *jump))
	}
	return hostEditSaved(host.ID)
}

func updateSavedHost(state *savedState, a tools.HostEditArgs) hostEditOutcome {
	index := catalogHostIndex(state.Hosts, a.HostID)
	if index < 0 {
		return hostEditFailure("not_found", "no saved host has id %s", a.HostID)
	}
	host := state.Hosts[index]
	previous := host
	if a.Protocol != nil && *a.Protocol != "" && *a.Protocol != protocolDisplayName(host.Protocol) {
		if !protocolUsesCredential(*a.Protocol) {
			host.Credential = ""
		}
		host.savedTransport = savedTransport{Protocol: protocolRecordName(*a.Protocol), Credential: host.Credential}
		if *a.Protocol == "web" {
			host.Port, host.User = 0, ""
		}
	}
	if a.TLS != nil {
		if protocolDisplayName(host.Protocol) != "spice" {
			return hostEditFailure("validation_error", "this host's protocol does not use tls")
		}
		host.TLS = *a.TLS
	}
	if a.Label != nil {
		label := strings.TrimSpace(*a.Label)
		if !validHostLabel(label) {
			return hostEditFailure("validation_error", "label is required and must have no control characters")
		}
		host.Label = label
	}
	if a.Address != nil {
		address := strings.TrimSpace(*a.Address)
		if !validImportedAddress(address) {
			return hostEditFailure("validation_error", "address must be non-empty with no spaces or control characters")
		}
		host.Address = address
	}
	if a.Port != nil {
		host.Port = uint16(*a.Port)
	}
	if a.User != nil {
		host.User = strings.TrimSpace(*a.User)
	}
	if a.Group != nil {
		group := normalizeHostGroupPath(*a.Group)
		if !validSavedHostGroup(group) {
			return hostEditFailure("validation_error", "group path is not valid: %s", group)
		}
		host.Group = group
	}
	if a.Tags != nil {
		host.Tags = cleanSavedTags(a.Tags)
	}
	if a.Notes != nil {
		host.Notes = *a.Notes
	}
	if a.CredentialID != nil {
		credentialID := strings.TrimSpace(*a.CredentialID)
		if credentialID != "" {
			if !protocolUsesCredential(protocolDisplayName(host.Protocol)) {
				return hostEditFailure("validation_error", "this host's protocol does not sign in with a saved credential")
			}
			entry, ok := catalogCredentialByID(state.Credentials, credentialID)
			if !ok {
				return hostEditFailure("not_found", "no saved credential has id %s", credentialID)
			}
			host.Credential = credentialID
			applyCredentialAuth(&host.savedTransport, entry)
		} else {
			host.Credential = credentialID
		}
	}
	if a.ProxyProfileID != nil {
		profileID := strings.TrimSpace(*a.ProxyProfileID)
		if profileID != "" && !catalogProxyProfileExists(state.ProxyProfiles, profileID) {
			return hostEditFailure("not_found", "no saved proxy profile has id %s", profileID)
		}
		host.ProxyProfile = profileID
	}
	if protocolDisplayName(host.Protocol) == "web" && !validWebURL(strings.TrimSpace(host.Address)) {
		return hostEditFailure("validation_error", "address must be an http or https URL")
	}
	if outcome := rejectDuplicateHost(state.Hosts, host, index); outcome != nil {
		return *outcome
	}
	state.Hosts[index] = host
	if a.JumpHostID != nil {
		jumpID := strings.TrimSpace(*a.JumpHostID)
		state.Proxies = removeTargetRoutes(state.Proxies, host.ID)
		if jumpID != "" {
			jumpHost, ok := catalogHostByID(state.Hosts, jumpID)
			if !ok {
				return hostEditFailure("not_found", "no saved host has id %s", jumpID)
			}
			if !hostIsSSH(jumpHost) {
				return hostEditFailure("validation_error", "jump host %s is not an SSH host", jumpID)
			}
			if jumpID == host.ID {
				return hostEditFailure("validation_error", "a host cannot jump through itself")
			}
			state.Proxies = append(state.Proxies, hostProxyRoute(host, jumpHost))
		}
	}
	if previous.Protocol != host.Protocol {
		state.AgentHosts = removeString(state.AgentHosts, host.ID)
		state.AgentFTPHosts = removeString(state.AgentFTPHosts, host.ID)
	}
	retainSavedHostGroups(state, previous, host)
	return hostEditSaved(host.ID)
}

func deleteSavedHost(state *savedState, a tools.HostEditArgs, connected func(string) bool) hostEditOutcome {
	index := catalogHostIndex(state.Hosts, a.HostID)
	if index < 0 {
		return hostEditFailure("not_found", "no saved host has id %s", a.HostID)
	}
	host := state.Hosts[index]
	if connected != nil && connected(host.ID) {
		return hostEditFailure("conflict", "host %s is connected through this server; disconnect it before deleting", host.ID)
	}
	var users []string
	for _, route := range state.Proxies {
		if route.JumpID == host.ID && route.TargetID != host.ID {
			users = append(users, route.TargetID)
		}
	}
	if len(users) > 0 {
		slices.Sort(users)
		users = slices.Compact(users)
		return hostEditFailure("conflict", "host %s is used as a jump host by %d host(s): %s", host.ID, len(users), strings.Join(users, ", "))
	}
	retainSavedHostGroups(state, host)
	state.Hosts = slices.Delete(state.Hosts, index, index+1)
	state.Proxies = removeTargetRoutes(state.Proxies, host.ID)
	state.AgentHosts = removeString(state.AgentHosts, host.ID)
	state.AgentFTPHosts = removeString(state.AgentFTPHosts, host.ID)
	return hostEditSaved(host.ID)
}

// retainSavedHostGroups makes the folders named by hosts part of the saved
// catalog before those hosts leave or change group, so a folder outlives its
// last host as it does in the window.
func retainSavedHostGroups(state *savedState, hosts ...savedHost) {
	for _, host := range hosts {
		for path := normalizeHostGroupPath(host.Group); path != ""; path = hostGroupParent(path) {
			found := false
			for index := range state.HostGroups {
				if state.HostGroups[index].Name == path {
					state.HostGroups[index].Explicit = true
					found = true
					break
				}
			}
			if !found {
				state.HostGroups = append(state.HostGroups, savedHostGroup{Name: path, Explicit: true})
			}
		}
	}
}

func createSavedHostGroup(state *savedState, a tools.HostEditArgs) hostEditOutcome {
	name := strings.TrimSpace(*a.Name)
	if !validHostGroupSegment(name) {
		return hostEditFailure("validation_error", "group name must be one non-empty path segment")
	}
	parent, ok := resolveSavedGroup(catalogGroupSet(*state), normalizeHostGroupPath(derefString(a.Parent)))
	if !ok {
		return hostEditFailure("not_found", "parent group %s does not exist", *a.Parent)
	}
	path := joinHostGroup(parent, name)
	if groupExistsFold(catalogGroupSet(*state), path) {
		return hostEditFailure("conflict", "a group named %s already exists", path)
	}
	state.HostGroups = append(state.HostGroups, savedHostGroup{Name: path, Explicit: true})
	return hostEditSaved("")
}

func renameSavedHostGroup(state *savedState, a tools.HostEditArgs) hostEditOutcome {
	name := normalizeHostGroupPath(*a.Name)
	newName := strings.TrimSpace(*a.NewName)
	if !validHostGroupSegment(newName) {
		return hostEditFailure("validation_error", "new_name must be one non-empty path segment")
	}
	target := joinHostGroup(hostGroupParent(name), newName)
	return remapSavedHostGroup(state, name, target)
}

func moveSavedHostGroup(state *savedState, a tools.HostEditArgs) hostEditOutcome {
	name := normalizeHostGroupPath(*a.Name)
	parent, ok := resolveSavedGroup(catalogGroupSet(*state), normalizeHostGroupPath(derefString(a.Parent)))
	if !ok {
		return hostEditFailure("not_found", "parent group %s does not exist", *a.Parent)
	}
	target := joinHostGroup(parent, hostGroupLeaf(name))
	return remapSavedHostGroup(state, name, target)
}

// remapSavedHostGroup moves a group and its subtree, with the hosts filed under
// it, to target. It mirrors the window's rename and move: the same prefix is
// replaced on every host and group inside the subtree.
func remapSavedHostGroup(state *savedState, path, target string) hostEditOutcome {
	groups := catalogGroupSet(*state)
	resolved, ok := resolveSavedGroup(groups, path)
	if !ok {
		return hostEditFailure("not_found", "no group %s exists", path)
	}
	path = resolved
	if path == target {
		return hostEditSaved("")
	}
	if hostGroupWithin(target, path) {
		return hostEditFailure("conflict", "a group cannot be moved into itself or a child")
	}
	for name := range groups {
		if !hostGroupWithin(name, path) && strings.EqualFold(name, target) {
			return hostEditFailure("conflict", "a group named %s already exists", target)
		}
	}
	// A move must not land two hosts on one identity. Check before changing
	// anything, so a refused move leaves the catalog as it was.
	moved := make(map[string]string, len(state.Hosts))
	for _, host := range state.Hosts {
		if hostGroupWithin(host.Group, path) {
			moved[host.ID] = target + strings.TrimPrefix(host.Group, path)
		}
	}
	if outcome := rejectMovedHostDuplicates(state.Hosts, moved); outcome != nil {
		return *outcome
	}
	for index := range state.Hosts {
		if group, moving := moved[state.Hosts[index].ID]; moving {
			state.Hosts[index].Group = group
		}
	}
	for index := range state.HostGroups {
		if hostGroupWithin(state.HostGroups[index].Name, path) {
			state.HostGroups[index].Name = target + strings.TrimPrefix(state.HostGroups[index].Name, path)
		}
	}
	return hostEditSaved("")
}

func deleteSavedHostGroup(state *savedState, a tools.HostEditArgs) hostEditOutcome {
	groups := catalogGroupSet(*state)
	path, ok := resolveSavedGroup(groups, normalizeHostGroupPath(*a.Name))
	if !ok {
		return hostEditFailure("not_found", "no group %s exists", *a.Name)
	}
	var hosts int
	for _, host := range state.Hosts {
		if hostGroupWithin(host.Group, path) {
			hosts++
		}
	}
	if hosts > 0 {
		return hostEditFailure("conflict", "group %s still holds %d host(s); move or delete them first", path, hosts)
	}
	var children int
	for name := range groups {
		if name != path && hostGroupWithin(name, path) {
			children++
		}
	}
	if children > 0 {
		return hostEditFailure("conflict", "group %s still has %d sub-group(s); remove them first", path, children)
	}
	kept := state.HostGroups[:0]
	for _, group := range state.HostGroups {
		if group.Name != path {
			kept = append(kept, group)
		}
	}
	state.HostGroups = kept
	return hostEditSaved("")
}

// ---------------------------------------------------------------------------
// Helpers

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func validHostLabel(label string) bool {
	return label != "" && len(label) <= 256 && !strings.ContainsFunc(label, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

func validSavedHostGroup(path string) bool {
	if path == "" {
		return true
	}
	if !validHostGroup(path) {
		return false
	}
	for _, segment := range strings.Split(path, "/") {
		if !validHostGroupSegment(segment) {
			return false
		}
	}
	return true
}

func cleanSavedTags(tags *[]string) []string {
	if tags == nil {
		return nil
	}
	var cleaned []string
	for _, tag := range *tags {
		tag = strings.TrimSpace(tag)
		if tag != "" && !slices.Contains(cleaned, tag) {
			cleaned = append(cleaned, tag)
		}
	}
	return cleaned
}

func catalogIDs(hosts []savedHost) map[string]struct{} {
	used := make(map[string]struct{}, len(hosts))
	for _, host := range hosts {
		used[host.ID] = struct{}{}
	}
	return used
}

func catalogHostIndex(hosts []savedHost, id string) int {
	for index, host := range hosts {
		if host.ID == id {
			return index
		}
	}
	return -1
}

func catalogHostByID(hosts []savedHost, id string) (savedHost, bool) {
	if index := catalogHostIndex(hosts, id); index >= 0 {
		return hosts[index], true
	}
	return savedHost{}, false
}

func catalogCredentialByID(credentials []savedCredential, id string) (savedCredential, bool) {
	for _, entry := range credentials {
		if entry.ID == id {
			return entry, true
		}
	}
	return savedCredential{}, false
}

// applyCredentialAuth makes a saved host sign in the way its identity does: a
// key identity pins the key and switches the host to key authentication, so the
// headless binding carries the login name and key the identity shares.
func applyCredentialAuth(transport *savedTransport, entry savedCredential) {
	if !strings.EqualFold(strings.TrimSpace(entry.Auth), "key") || strings.TrimSpace(entry.Key) == "" {
		return
	}
	transport.Authentication = "key"
	transport.Identity = strings.TrimSpace(entry.Key)
}

func catalogProxyProfileExists(profiles []savedProxyProfile, id string) bool {
	for _, profile := range profiles {
		if profile.ID == id {
			return true
		}
	}
	return false
}

func hostIsSSH(host savedHost) bool { return host.Protocol == "" }

func protocolRecordName(protocol string) string {
	if protocol == "ssh" {
		return ""
	}
	return protocol
}

func protocolDisplayName(protocol string) string {
	if protocol == "" {
		return "ssh"
	}
	return protocol
}

func protocolUsesCredential(protocol string) bool {
	switch protocol {
	case "ssh", "telnet", "vnc", "rdp", "spice":
		return true
	}
	return false
}

func protocolHostProtocol(protocol string) hostProtocol {
	switch protocol {
	case "telnet":
		return protocolTelnet
	case "serial":
		return protocolSerial
	case "vnc":
		return protocolVNC
	case "rdp":
		return protocolRDP
	case "spice":
		return protocolSPICE
	case "wsl":
		return protocolWSL
	case "local":
		return protocolLocal
	case "adb":
		return protocolADB
	case "hdc":
		return protocolHDC
	case "web":
		return protocolWeb
	}
	return protocolSSH
}

func effectiveSavedPort(host savedHost) uint16 {
	if host.Port != 0 {
		return host.Port
	}
	return (Host{Protocol: protocolHostProtocol(protocolDisplayName(host.Protocol))}).defaultPort()
}

// hostIdentity is what makes two catalog rows the same entry for a create: the
// same name in the same group, or the same destination.
func nameAndGroup(host savedHost) string {
	return strings.ToLower(strings.TrimSpace(host.Label)) + "\x00" + strings.ToLower(normalizeHostGroupPath(host.Group))
}

func endpointIdentity(host savedHost) string {
	return fmt.Sprintf("%s\x00%s\x00%d", protocolDisplayName(host.Protocol), strings.ToLower(strings.TrimSpace(host.Address)), effectiveSavedPort(host))
}

// rejectDuplicateHost refuses a create or update that repeats another host's
// name in its group or a non-SSH destination. SSH profiles may share a
// destination, for example when logging into a bastion with separate accounts.
// skip is the index of the host being updated, or -1 for a create.
func rejectDuplicateHost(hosts []savedHost, candidate savedHost, skip int) *hostEditOutcome {
	for index, host := range hosts {
		if index == skip {
			continue
		}
		if nameAndGroup(host) == nameAndGroup(candidate) {
			outcome := hostEditFailure("conflict", "a host named %q already exists in group %q (id %s)", candidate.Label, normalizeHostGroupPath(candidate.Group), host.ID)
			return &outcome
		}
		if !hostIsSSH(candidate) && endpointIdentity(host) == endpointIdentity(candidate) {
			outcome := hostEditFailure("conflict", "a host at %s port %d already exists (id %s)", candidate.Address, effectiveSavedPort(candidate), host.ID)
			return &outcome
		}
	}
	return nil
}

// rejectMovedHostDuplicates refuses a group move that would land two hosts on
// one identity.
func rejectMovedHostDuplicates(hosts []savedHost, moved map[string]string) *hostEditOutcome {
	seen := make(map[string]string, len(hosts))
	for _, host := range hosts {
		group, moving := moved[host.ID]
		if moving {
			host.Group = group
		}
		key := nameAndGroup(host) + "\x00" + endpointIdentity(host)
		if other, ok := seen[key]; ok && other != host.ID {
			outcome := hostEditFailure("conflict", "moving group would put two hosts on one entry (%q and %q)", other, host.ID)
			return &outcome
		}
		seen[key] = host.ID
	}
	return nil
}

func hostProxyRoute(target, jump savedHost) savedProxy {
	return savedProxy{
		TargetID: target.ID, JumpID: jump.ID,
		TargetAddress: target.Address, TargetUser: target.User, TargetPort: effectiveSavedPort(target),
		JumpAddress: jump.Address, JumpUser: jump.User, JumpPort: effectiveSavedPort(jump),
	}
}

func removeTargetRoutes(routes []savedProxy, targetID string) []savedProxy {
	kept := routes[:0]
	for _, route := range routes {
		if route.TargetID != targetID {
			kept = append(kept, route)
		}
	}
	return kept
}

func removeString(values []string, drop string) []string {
	kept := values[:0]
	for _, value := range values {
		if value != drop {
			kept = append(kept, value)
		}
	}
	return kept
}

// catalogGroupSet is every group path a state carries: the explicit ones, and
// those a host's group path implies along with their ancestors.
func catalogGroupSet(state savedState) map[string]bool {
	set := make(map[string]bool, len(state.HostGroups)+4)
	for _, group := range state.HostGroups {
		if !hostGroupIsBucket(group.Name) {
			set[group.Name] = true
		}
	}
	for _, host := range state.Hosts {
		for path := normalizeHostGroupPath(host.Group); path != ""; path = hostGroupParent(path) {
			set[path] = true
		}
	}
	return set
}

// resolveSavedGroup returns the stored spelling of a group path, matching case
// insensitively as the group picker does, or false when no such group exists.
func resolveSavedGroup(set map[string]bool, path string) (string, bool) {
	if path == "" {
		return "", true
	}
	if set[path] {
		return path, true
	}
	for name := range set {
		if strings.EqualFold(name, path) {
			return name, true
		}
	}
	return path, false
}

func groupExistsFold(set map[string]bool, path string) bool {
	_, ok := resolveSavedGroup(set, path)
	return ok
}

// ---------------------------------------------------------------------------
// Output

type savedHostView struct {
	ID             string   `json:"id"`
	Protocol       string   `json:"protocol"`
	Label          string   `json:"label"`
	Address        string   `json:"address"`
	Port           uint16   `json:"port"`
	User           string   `json:"user,omitempty"`
	Group          string   `json:"group"`
	Tags           []string `json:"tags,omitempty"`
	Notes          string   `json:"notes,omitempty"`
	CredentialID   string   `json:"credential_id,omitempty"`
	JumpHostID     string   `json:"jump_host_id,omitempty"`
	JumpHostIDs    []string `json:"jump_host_ids,omitempty"`
	ProxyProfileID string   `json:"proxy_profile_id,omitempty"`
	TLS            bool     `json:"tls,omitempty"`
	AgentOpen      bool     `json:"agent_open"`
}

func hostViewOf(state savedState, host savedHost) savedHostView {
	open := false
	grants := state.AgentHosts
	if host.Protocol == "ftp" {
		grants = state.AgentFTPHosts
	}
	for _, id := range grants {
		if id == host.ID {
			open = true
			break
		}
	}
	var jumps []string
	for _, route := range state.Proxies {
		if route.TargetID == host.ID && route.JumpID != "" {
			jumps = append(jumps, route.JumpID)
		}
	}
	slices.Sort(jumps)
	jump := ""
	if len(jumps) > 0 {
		jump = jumps[0]
	}
	return savedHostView{
		ID: host.ID, Protocol: protocolDisplayName(host.Protocol), Label: host.Label,
		Address: host.Address, Port: effectiveSavedPort(host), User: host.User, Group: normalizeHostGroupPath(host.Group),
		Tags: host.Tags, Notes: host.Notes, CredentialID: host.Credential,
		JumpHostID: jump, JumpHostIDs: jumps, ProxyProfileID: host.ProxyProfile,
		TLS: host.Protocol == "spice" && host.TLS, AgentOpen: open,
	}
}

func hostListJSON(state savedState, a tools.HostQueryArgs) string {
	query := strings.ToLower(strings.TrimSpace(a.Query))
	var views []savedHostView
	for _, host := range state.Hosts {
		if query != "" && !hostMatchesQuery(host, query) {
			continue
		}
		views = append(views, hostViewOf(state, host))
	}
	start := min(a.Offset, len(views))
	end := min(start+a.Limit, len(views))
	page := struct {
		Status     string          `json:"status"`
		Hosts      []savedHostView `json:"hosts"`
		NextOffset *int            `json:"next_offset"`
	}{Status: "ok", Hosts: views[start:end]}
	if end < len(views) {
		next := end
		page.NextOffset = &next
	}
	raw, _ := json.Marshal(page)
	return string(raw)
}

func hostMatchesQuery(host savedHost, query string) bool {
	return strings.Contains(strings.ToLower(host.Label), query) ||
		strings.Contains(strings.ToLower(host.Address), query) ||
		strings.Contains(strings.ToLower(normalizeHostGroupPath(host.Group)), query)
}

func hostReadJSON(state savedState, a tools.HostQueryArgs) string {
	host, ok := catalogHostByID(state.Hosts, a.ID)
	if !ok {
		return hostFailureJSON("not_found", "no saved host has id %s", a.ID)
	}
	raw, _ := json.Marshal(struct {
		Status string        `json:"status"`
		Host   savedHostView `json:"host"`
	}{"ok", hostViewOf(state, host)})
	return string(raw)
}

func hostGroupsJSON(state savedState, a tools.HostQueryArgs) string {
	set := catalogGroupSet(state)
	names := make([]string, 0, len(set))
	for name := range set {
		names = append(names, name)
	}
	slices.Sort(names)
	query := strings.ToLower(strings.TrimSpace(a.Query))
	type groupView struct {
		Name     string `json:"name"`
		Explicit bool   `json:"explicit"`
		Hosts    int    `json:"hosts"`
	}
	explicit := make(map[string]bool, len(state.HostGroups))
	for _, group := range state.HostGroups {
		explicit[group.Name] = true
	}
	var views []groupView
	for _, name := range names {
		if query != "" && !strings.Contains(strings.ToLower(name), query) {
			continue
		}
		count := 0
		for _, host := range state.Hosts {
			if hostGroupWithin(normalizeHostGroupPath(host.Group), name) {
				count++
			}
		}
		views = append(views, groupView{Name: name, Explicit: explicit[name], Hosts: count})
	}
	start := min(a.Offset, len(views))
	end := min(start+a.Limit, len(views))
	page := struct {
		Status     string      `json:"status"`
		Groups     []groupView `json:"groups"`
		NextOffset *int        `json:"next_offset"`
	}{Status: "ok", Groups: views[start:end]}
	if end < len(views) {
		next := end
		page.NextOffset = &next
	}
	raw, _ := json.Marshal(page)
	return string(raw)
}

func hostFailureJSON(status, format string, args ...any) string {
	raw, _ := json.Marshal(struct {
		Status  string `json:"status"`
		Message string `json:"message"`
	}{status, fmt.Sprintf(format, args...)})
	return string(raw)
}
