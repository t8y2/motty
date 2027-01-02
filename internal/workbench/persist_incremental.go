package workbench

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"

	"motty/internal/buildinfo"
	"motty/internal/configstore"
)

// savedFieldChange names one top-level field of savedState that differs
// between two snapshots, and carries its current value for the incremental
// writer.
type savedFieldChange struct {
	name  string
	value any
}

// changedSavedFields lists the top-level fields that differ between two
// snapshots. Comparing field by field tells a one-field save from a mixed one
// and lets the incremental writer encode only what changed.
func changedSavedFields(previous, current savedState) []savedFieldChange {
	before, after := reflect.ValueOf(previous), reflect.ValueOf(current)
	kind := before.Type()
	var changes []savedFieldChange
	for index := 0; index < kind.NumField(); index++ {
		if reflect.DeepEqual(before.Field(index).Interface(), after.Field(index).Interface()) {
			continue
		}
		name, _, _ := strings.Cut(kind.Field(index).Tag.Get("json"), ",")
		changes = append(changes, savedFieldChange{name: name, value: after.Field(index).Interface()})
	}
	return changes
}

// windowOwnFields are the saved fields a window writes about its own work and
// place rather than about configuration: where it sits on screen, and when it
// last dialed a host. The store merges the dials of every window rather than
// replacing them, so another window has nothing to read back from one.
var windowOwnFields = map[string]bool{
	"window_x": true, "window_y": true, "window_width": true, "window_height": true, "window_maximized": true,
	"recent_connections": true,
}

// changesConfiguration reports whether a save changed configuration that every
// window of the process shows, rather than only this window's own work: the tabs
// it has open, the deck they fill, and the records of its own place and dials.
// The other windows read the first kind back from the store, so only it is worth
// telling them about; opening, closing or moving a tab happens too often to wake
// them.
func changesConfiguration(changes []savedFieldChange) bool {
	for _, change := range changes {
		if isWorkspaceField(change.name) || windowOwnFields[change.name] {
			continue
		}
		return true
	}
	return false
}

// writeChangedFields stores several changed top-level fields in one commit.
// Every record and device value that did not change is reused from base; only
// the changed lists, settings and device keys are encoded. The host group list
// is split the same way as the full encoder: records carry no collapsed flag,
// and the collapsed names go into this device's own JSON. handled is false only
// for a state version field.
func writeChangedFields(store *configstore.Store, base *configBase, defaults configDefaults, changes []savedFieldChange) (shared, handled bool, err error) {
	return writeChangedFieldsGuarded(store, base, defaults, changes, nil)
}

func writeChangedFieldsGuarded(store *configstore.Store, base *configBase, defaults configDefaults, changes []savedFieldChange, expectedKinds []string) (shared, handled bool, err error) {
	var entries []configstore.Entry
	records := false
	for _, c := range changes {
		if _, entity := entityByField(c.name); entity || syncedSettings[c.name] || deviceSettings[c.name] {
			records = true
			break
		}
	}
	if records {
		entries = make([]configstore.Entry, 0, len(base.payloads)+len(changes))
		for key, payload := range base.payloads {
			entries = append(entries, configstore.Entry{Kind: key.Kind, ID: key.ID, Payload: payload})
		}
	}
	releaseLocal := map[string]json.RawMessage{}
	if len(base.local) > 0 {
		if err := json.Unmarshal(base.local, &releaseLocal); err != nil {
			return false, true, err
		}
	}
	developmentLocal := map[string]json.RawMessage{}
	if buildinfo.Development && len(base.development) > 0 {
		if err := json.Unmarshal(base.development, &developmentLocal); err != nil {
			return false, true, err
		}
	}
	windowLocal := map[string]json.RawMessage{}
	if base.windowName != "" && len(base.window) > 0 {
		if err := json.Unmarshal(base.window, &windowLocal); err != nil {
			return false, true, err
		}
	}
	releaseChanged, developmentChanged, windowChanged := false, false, false
	nextOrd := base.maxOrd
	for _, change := range changes {
		if change.name == "host_groups" {
			entity, _ := entityByField(change.name)
			groups := change.value.([]savedHostGroup)
			collapsed := make([]string, 0, len(groups))
			stripped := make([]savedHostGroup, len(groups))
			for index, group := range groups {
				if group.Collapsed {
					collapsed = append(collapsed, group.Name)
				}
				group.Collapsed = false // a device's own view, not the shared list
				stripped[index] = group
			}
			entries = withoutKind(entries, entity.kind)
			entries, nextOrd, err = appendEntityEntries(entries, base, defaults, entity, stripped, nextOrd)
			if err != nil {
				return false, true, err
			}
			changed, err := setLocalField(releaseLocal, collapsedGroupsKey, collapsed)
			if err != nil {
				return false, true, err
			}
			releaseChanged = releaseChanged || changed
			continue
		}
		if change.name == "ai_providers" {
			// A nil provider list means "not read yet", which splitState keeps as
			// the records already in base.
			value := reflect.ValueOf(change.value)
			if value.Kind() == reflect.Ptr && value.IsNil() {
				continue
			}
		}
		entity, isEntity := entityByField(change.name)
		switch {
		case isEntity:
			entries = withoutKind(entries, entity.kind)
			entries, nextOrd, err = appendEntityEntries(entries, base, defaults, entity, change.value, nextOrd)
			if err != nil {
				return false, true, err
			}
			// Notes and folders linked to files are this device's own, not shared
			// records.
			var linked any
			switch items := change.value.(type) {
			case []savedNote:
				linked = linkedSavedNotes(items)
			case []savedNoteFolder:
				linked = linkedSavedFolders(items)
			}
			if linked != nil {
				changed, err := setLocalField(releaseLocal, linkedLocalKey(entity.kind), linked)
				if err != nil {
					return false, true, err
				}
				releaseChanged = releaseChanged || changed
			}
		case syncedSettings[change.name]:
			entries = withoutEntry(entries, configstore.Key{Kind: kindSetting, ID: change.name})
			entries, err = appendSettingEntry(entries, base, defaults, kindSetting, change.name, change.value)
			if err != nil {
				return false, true, err
			}
		case deviceSettings[change.name]:
			key := configstore.Key{Kind: kindDeviceSetting, ID: change.name}
			if change.name == "sync_excluded" {
				if _, opaque := base.opaque[syncExcludedKey]; opaque {
					return false, true, fmt.Errorf("%s %s: %w", key.Kind, key.ID, configstore.ErrConflict)
				}
			}
			if change.name == "sync_scope_generation" {
				if _, opaque := base.opaque[syncScopeGenerationKey]; opaque {
					continue
				}
				if _, opaque := base.opaque[syncExcludedKey]; opaque {
					continue
				}
			}
			entries = withoutEntry(entries, key)
			entries, err = appendSettingEntry(entries, base, defaults, kindDeviceSetting, change.name, change.value)
			if err != nil {
				return false, true, err
			}
		case stateVersionFields[change.name]:
			return false, false, nil
		case windowStateFields[change.name] && base.windowName != "":
			changed, err := setLocalField(windowLocal, change.name, change.value)
			if err != nil {
				return false, true, err
			}
			windowChanged = windowChanged || changed
		default:
			target := releaseLocal
			developmentField := buildinfo.Development && isWorkspaceField(change.name)
			if developmentField {
				target = developmentLocal
			}
			changed, err := setLocalField(target, change.name, change.value)
			if err != nil {
				return false, true, err
			}
			if developmentField {
				developmentChanged = developmentChanged || changed
			} else {
				releaseChanged = releaseChanged || changed
			}
		}
	}
	local := localWrite{state: base.local, windowName: base.windowName, window: base.window}
	if releaseChanged {
		local.state, err = json.Marshal(releaseLocal)
		if err != nil {
			return false, true, err
		}
	}
	if windowChanged {
		local.window, err = json.Marshal(windowLocal)
		if err != nil {
			return false, true, err
		}
	}
	if buildinfo.Development {
		local.includeDevelopment = true
		local.development = base.development
		if developmentChanged {
			local.development, err = json.Marshal(developmentLocal)
			if err != nil {
				return false, true, err
			}
		}
	}
	if !records {
		shared, err = writeDeltaGuarded(store, base, nil, nil, nil, local, expectedKinds)
		return shared, true, err
	}
	sortEntries(entries)
	shared, err = writeEntriesGuarded(store, base, entries, local, expectedKinds)
	if err == nil {
		base.maxOrd = nextOrd
	}
	return shared, true, err
}

func entityByField(name string) (entityField, bool) {
	for _, entity := range entityFields {
		if entity.field == name {
			return entity, true
		}
	}
	return entityField{}, false
}

// The UI allows named rules with identical endpoints. Match the suffixes
// used by the record writer when looking up their positions.
func nextEntityID(used map[string]bool, id string) string {
	unique := id
	for number := 2; used[unique]; number++ {
		unique = fmt.Sprintf("%s#%d", id, number)
	}
	used[unique] = true
	return unique
}

// A forward's record key includes its ports, so an edit can replace the
// key in the middle of the list. Assign existing and fresh positions in
// display order, retaining gaps left by deleted rules.
func (base *configBase) forwardPositions(forwards []savedForward, nextOrd int64) (map[string]int64, int64) {
	used := make(map[string]bool, len(forwards))
	keys := make([]string, len(forwards))
	positions := make([]int64, len(forwards))
	for i, forward := range forwards {
		keys[i] = nextEntityID(used, savedForwardRecordID(forward))
		key := configstore.Key{Kind: "forward", ID: keys[i]}
		ord, known := base.ords[key]
		if !known {
			nextOrd++
			ord = nextOrd
		}
		positions[i] = ord
	}
	slices.Sort(positions)
	for i := 1; i < len(positions); i++ {
		if positions[i] <= positions[i-1] {
			positions[i] = positions[i-1] + 1
			nextOrd = max(nextOrd, positions[i])
		}
	}
	desired := make(map[string]int64, len(keys))
	for i, id := range keys {
		desired[id] = positions[i]
	}
	return desired, nextOrd
}

// appendEntityEntries appends the current records of one changed list to
// entries. It uses the same id, ordering, default and delete rules as
// splitState.
func appendEntityEntries(entries []configstore.Entry, base *configBase, defaults configDefaults, entity entityField, value any, nextOrd int64) ([]configstore.Entry, int64, error) {
	// The host list is saved one record at a time: an edit of one host must not
	// re-encode the whole catalog. The generic path below is kept for lists
	// whose keys are derived from their content and for duplicate or anonymous
	// host ids, whose record keys depend on the order.
	var desired map[string]int64
	if entity.kind == kindHost {
		if hosts, ok := value.([]savedHost); ok && uniqueHostIDs(hosts) {
			return appendHostEntries(entries, base, defaults, hosts, nextOrd)
		}
	}
	if snippets, ok := value.([]savedSnippet); entity.kind == kindSnippet && ok {
		return appendSnippetEntries(entries, base, defaults, snippets, nextOrd)
	}
	if entity.kind == "note" {
		if notes, ok := value.([]savedNote); ok {
			return appendNoteEntries(entries, nil, base, defaults, notes, nextOrd)
		}
	}
	if entity.kind == "note-folder" {
		if folders, ok := value.([]savedNoteFolder); ok {
			return appendNoteFolderEntries(entries, nil, base, defaults, folders, nextOrd)
		}
	}
	if groups, ok := value.([]savedSnippetGroup); ok && entity.kind == kindSnippetGroup {
		desired, nextOrd = reorderedOrdinals(base, entity.kind, groups, func(g *savedSnippetGroup) string { return boundKey(g.Name) }, nextOrd)
	}
	if templates, ok := value.([]WorkspaceTemplate); ok && entity.kind == kindWorkspaceTemplate {
		desired, nextOrd = reorderedOrdinals(base, entity.kind, templates, func(t *WorkspaceTemplate) string { return t.ID }, nextOrd)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, nextOrd, err
	}
	var items []json.RawMessage
	if entity.single {
		if !bytes.Equal(raw, []byte("null")) {
			items = []json.RawMessage{raw}
		}
	} else if err := json.Unmarshal(raw, &items); err != nil {
		return nil, nextOrd, err
	}
	if forwards, ok := value.([]savedForward); ok && entity.kind == "forward" {
		desired, nextOrd = base.forwardPositions(forwards, nextOrd)
	}
	used := map[string]bool{}
	for _, item := range items {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(item, &fields); err != nil {
			return nil, nextOrd, err
		}
		if linkedLocalKey(entity.kind) != "" && isLinkedNote(fields) {
			continue // kept in this device's own state, see linkedNotesKey
		}
		id := boundKey(entity.key(fields))
		if id == "" {
			continue // nothing names it, so nothing can be synced about it
		}
		id = nextEntityID(used, id)
		key := configstore.Key{Kind: entity.kind, ID: id}
		if _, held := base.payloads[key]; !held && defaults[key] == string(item) {
			continue
		}
		ord, known := base.ords[key]
		if want, reassigned := desired[key.ID]; reassigned {
			ord, known = want, true
		}
		if !known {
			nextOrd++
			ord = nextOrd
		}
		payload, err := json.Marshal(recordPayload{Ord: ord, Data: item})
		if err != nil {
			return nil, nextOrd, err
		}
		entries = append(entries, configstore.Entry{Kind: entity.kind, ID: id, Payload: payload})
	}
	return entries, nextOrd, nil
}

const kindHost = "host"

// sameSavedHost reports whether two saved hosts hold the same state. It compares
// field by field instead of reflect.DeepEqual, which allocates an interface box
// and a visited map per call, three hundred times per save on a large catalog.
func sameSavedHost(left, right savedHost) bool {
	return left.Color == right.Color && left.ID == right.ID && left.Label == right.Label &&
		left.Group == right.Group && slices.Equal(left.Tags, right.Tags) && left.Notes == right.Notes && left.Icon == right.Icon &&
		left.Address == right.Address && left.User == right.User && left.Port == right.Port &&
		left.System == right.System && left.ProbesAnswered == right.ProbesAnswered && left.ProbesRefused == right.ProbesRefused &&
		left.Protocol == right.Protocol && left.FTPMode == right.FTPMode && left.Encoding == right.Encoding && left.AutoMirror == right.AutoMirror &&
		left.WSLDirectory == right.WSLDirectory && left.WSLNoGUI == right.WSLNoGUI &&
		left.LocalDirectory == right.LocalDirectory &&
		left.Terminal == right.Terminal && left.ETPort == right.ETPort &&
		left.Line == right.Line && left.Flow == right.Flow && left.ReceiveCRLF == right.ReceiveCRLF &&
		left.Backspace == right.Backspace && left.DeleteKey == right.DeleteKey && left.EnterCRLF == right.EnterCRLF &&
		sameSavedValue(left.Proxy, right.Proxy) &&
		left.ProxyProfile == right.ProxyProfile && left.ProxyBypass == right.ProxyBypass &&
		left.Algorithms == right.Algorithms && left.AlgorithmList == right.AlgorithmList &&
		left.Authentication == right.Authentication && left.Identity == right.Identity && left.Credential == right.Credential &&
		left.AppendTOTP == right.AppendTOTP &&
		left.SSHOptions.Equal(right.SSHOptions) && left.IdentitiesOnly == right.IdentitiesOnly &&
		left.ForwardX11 == right.ForwardX11 && left.AgentForward == right.AgentForward && left.ShareTabs == right.ShareTabs &&
		left.InteractiveOnly == right.InteractiveOnly && left.InteractiveSFTP == right.InteractiveSFTP && left.DeviceConsole == right.DeviceConsole &&
		left.NoHistory == right.NoHistory && left.NoShellIntegration == right.NoShellIntegration && left.Sixel == right.Sixel &&
		left.AutoRecord == right.AutoRecord && left.LoginCommand == right.LoginCommand && left.SetEnv == right.SetEnv &&
		left.PromptUsername == right.PromptUsername && left.SkipGlobalLogin == right.SkipGlobalLogin && left.LoginCommandPolicy == right.LoginCommandPolicy && left.LoginSnippet == right.LoginSnippet && left.LoginPrompt == right.LoginPrompt && left.Transfer == right.Transfer &&
		left.SFTPLocalStart == right.SFTPLocalStart && left.SFTPRemoteStart == right.SFTPRemoteStart &&
		left.ContainerTool == right.ContainerTool &&
		left.IdleKeepAliveSeconds == right.IdleKeepAliveSeconds && left.IdleInput == right.IdleInput &&
		left.IdleInputCustom == right.IdleInputCustom &&
		slices.Equal(left.RemoteLogPaths, right.RemoteLogPaths) &&
		left.ViaSSH == right.ViaSSH && left.Clipboard == right.Clipboard && left.ReadOnly == right.ReadOnly && left.ShowLocalPointer == right.ShowLocalPointer && left.Console == right.Console &&
		left.NoAudio == right.NoAudio && left.Microphone == right.Microphone && left.AllMonitors == right.AllMonitors && left.SharedFolder == right.SharedFolder && left.SharedDrives == right.SharedDrives && left.AlternateShell == right.AlternateShell &&
		left.StandardSecurity == right.StandardSecurity && left.StandardFallback == right.StandardFallback && left.TLSOnly == right.TLSOnly && left.LegacyTLS == right.LegacyTLS &&
		left.RawNTLM == right.RawNTLM && left.NoH264 == right.NoH264 &&
		left.AutoFullscreen == right.AutoFullscreen && left.FullscreenMonitor == right.FullscreenMonitor &&
		left.ReconnectOnResize == right.ReconnectOnResize &&
		left.Chromeless == right.Chromeless && left.TLS == right.TLS &&
		left.VNCAuthOnly == right.VNCAuthOnly &&
		left.ColorDepth == right.ColorDepth && left.DesktopEncoding == right.DesktopEncoding &&
		left.DesktopWidth == right.DesktopWidth && left.DesktopHeight == right.DesktopHeight &&
		left.DesktopScale == right.DesktopScale &&
		left.DesktopScreen == right.DesktopScreen && sameSavedValue(left.DesktopRegion, right.DesktopRegion) &&
		sameSavedValue(left.Effects, right.Effects)
}

func sameSavedValue[T comparable](left, right *T) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
}

// uniqueHostIDs reports whether every host has a non-empty id of its own, which
// is what lets appendHostEntries key its cache by id.
func uniqueHostIDs(hosts []savedHost) bool {
	if len(hosts) < 2 {
		return len(hosts) == 0 || hosts[0].ID != ""
	}
	seen := make(map[string]struct{}, len(hosts))
	for _, host := range hosts {
		if host.ID == "" {
			return false
		}
		if _, duplicate := seen[host.ID]; duplicate {
			return false
		}
		seen[host.ID] = struct{}{}
	}
	return true
}

// reorderedOrdinals redistributes the list's existing positions when their
// order changes, without renumbering unrelated records. New folder keys can
// be renames in the middle of the list and participate in the redistribution.
// Other new records get fresh positions from the writer. Concurrent additions
// can leave ties.
func reorderedOrdinals[T any](base *configBase, kind string, items []T, id func(*T) string, nextOrd int64) (map[string]int64, int64) {
	held := make([]int64, 0, len(items))
	moved := false
	for i := range items {
		ord, known := base.ords[configstore.Key{Kind: kind, ID: id(&items[i])}]
		if !known {
			// A renamed folder has a new record key, but must keep its
			// position among its siblings even before the first save.
			if kind != kindSnippetGroup {
				continue
			}
			nextOrd++
			ord = nextOrd
			moved = true
		}
		if len(held) > 0 && ord <= held[len(held)-1] {
			moved = true
		}
		held = append(held, ord)
	}
	if !moved {
		return nil, nextOrd
	}
	slices.Sort(held)
	for i := 1; i < len(held); i++ {
		if held[i] <= held[i-1] {
			held[i] = held[i-1] + 1
		}
	}
	desired := make(map[string]int64, len(held))
	for i := range items {
		key := configstore.Key{Kind: kind, ID: id(&items[i])}
		if _, known := base.ords[key]; known || kind == kindSnippetGroup {
			desired[key.ID] = held[0]
			nextOrd = max(nextOrd, held[0])
			held = held[1:]
		}
	}
	return desired, nextOrd
}

// appendHostEntries appends the host records, reusing the record of every host
// that did not change since the last save. It applies the same id, ordinal,
// default and skip rules as the generic appendEntityEntries path.
//
// hosts is the catalog order the caller means to keep. A slice whose order does
// not match the ordinals the base holds is taken as a deliberate move and
// renumbered; a slice in a different order would otherwise rewrite positions the
// user never changed.
func appendHostEntries(entries []configstore.Entry, base *configBase, defaults configDefaults, hosts []savedHost, nextOrd int64) ([]configstore.Entry, int64, error) {
	if base.hostRecords == nil {
		base.hostRecords = make(map[string]hostRecord, len(hosts))
	}

	desired, nextOrd := reorderedOrdinals(base, kindHost, hosts, func(h *savedHost) string { return h.ID }, nextOrd)

	for _, host := range hosts {
		key := configstore.Key{Kind: kindHost, ID: host.ID}
		ord, known := base.ords[key]
		if want, reassigned := desired[host.ID]; reassigned {
			ord = want
		}
		if record, cached := base.hostRecords[host.ID]; cached && known && record.ord == ord && sameSavedHost(record.host, host) {
			entries = append(entries, configstore.Entry{Kind: kindHost, ID: host.ID, Payload: record.payload})
			continue
		}
		raw, err := json.Marshal(host)
		if err != nil {
			return nil, nextOrd, err
		}
		if _, held := base.payloads[key]; !held && defaults[key] == string(raw) {
			continue
		}
		if !known {
			nextOrd++
			ord = nextOrd
		}
		payload, err := json.Marshal(recordPayload{Ord: ord, Data: raw})
		if err != nil {
			return nil, nextOrd, err
		}
		entries = append(entries, configstore.Entry{Kind: kindHost, ID: host.ID, Payload: payload})
		base.hostRecords[host.ID] = hostRecord{host: host, ord: ord, payload: payload}
	}
	return entries, nextOrd, nil
}

// appendSettingEntry appends one changed shared setting. A setting left at its
// zero value has no record, exactly as the omitted field in splitState's JSON
// has none, so no entry is added and the base's old record is deleted.
func appendSettingEntry(entries []configstore.Entry, base *configBase, defaults configDefaults, kind, name string, value any) ([]configstore.Entry, error) {
	omitted := reflect.ValueOf(value).IsZero()
	if v := reflect.ValueOf(value); v.Kind() == reflect.Slice || v.Kind() == reflect.Map {
		omitted = v.Len() == 0
	}
	if omitted {
		return entries, nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	key := configstore.Key{Kind: kind, ID: name}
	if _, held := base.payloads[key]; !held && defaults[key] == string(data) {
		return entries, nil
	}
	payload, err := json.Marshal(recordPayload{Data: data})
	if err != nil {
		return nil, err
	}
	return append(entries, configstore.Entry{Kind: key.Kind, ID: key.ID, Payload: payload}), nil
}

// setLocalField updates or drops one key of this device's own JSON object. It
// reports whether the object changed.
func setLocalField(local map[string]json.RawMessage, name string, value any) (bool, error) {
	omitted := reflect.ValueOf(value).IsZero()
	if v := reflect.ValueOf(value); v.Kind() == reflect.Slice || v.Kind() == reflect.Map {
		omitted = v.Len() == 0
	}
	if omitted {
		if _, present := local[name]; !present {
			return false, nil
		}
		delete(local, name)
		return true, nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return false, err
	}
	if bytes.Equal(local[name], data) {
		return false, nil
	}
	local[name] = data
	return true, nil
}

func withoutKind(entries []configstore.Entry, kind string) []configstore.Entry {
	kept := entries[:0]
	for _, entry := range entries {
		if entry.Kind != kind {
			kept = append(kept, entry)
		}
	}
	return kept
}

func withoutEntry(entries []configstore.Entry, key configstore.Key) []configstore.Entry {
	kept := entries[:0]
	for _, entry := range entries {
		if entry.Kind != key.Kind || entry.ID != key.ID {
			kept = append(kept, entry)
		}
	}
	return kept
}

func sortEntries(entries []configstore.Entry) {
	sort.Slice(entries, func(left, right int) bool {
		if entries[left].Kind != entries[right].Kind {
			return entries[left].Kind < entries[right].Kind
		}
		return entries[left].ID < entries[right].ID
	})
}
