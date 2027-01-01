package workbench

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/vivaui/viva/text/collation"
	"motty/internal/sshconn"
)

const (
	hostCatalogSchemaVersion = 4
	maxHostTags              = 12
	maxHostTagRunes          = 32
)

const hostCatalogFormat = "motty-host-catalog"

type hostIcon uint8

const (
	hostIconAuto hostIcon = iota
	hostIconServer
	hostIconTerminal
	hostIconGlobe
	hostIconKey
	// hostIconDesktop is the generic remote-desktop glyph, for VNC/RDP hosts
	// whose system is not known.
	hostIconDesktop
	// hostIconSerial is the serial-port glyph, for a host opened over a serial
	// line rather than a network.
	hostIconSerial
	// hostIconSystem and the values above it are a system's badge: the value is
	// hostIconSystem plus the sshconn.RemoteSystem.
	hostIconSystem
)

// hostIconOf is the icon that shows a system's badge.
func hostIconOf(system sshconn.RemoteSystem) hostIcon { return hostIconSystem + hostIcon(system) }

// autoIconSystem is the system the automatic icon shows: the one the host was
// detected to run, or, before there is one, the system its protocol can only
// be. RDP is Microsoft's remote desktop, whose account is the Windows user's
// (FieldRDPUser), so a host added as RDP is a Windows host. VNC runs on any
// system, so it stays unknown and keeps the generic desktop glyph.
func autoIconSystem(system sshconn.RemoteSystem, protocol hostProtocol) sshconn.RemoteSystem {
	if system != sshconn.SystemUnknown {
		return system
	}
	if protocol == protocolRDP {
		return sshconn.SystemWindows
	}
	return sshconn.SystemUnknown
}

// system is the system whose badge the icon shows, if it shows one.
func (icon hostIcon) system() (sshconn.RemoteSystem, bool) {
	if icon < hostIconSystem {
		return sshconn.SystemUnknown, false
	}
	system := sshconn.RemoteSystem(icon - hostIconSystem)
	return system, system != sshconn.SystemUnknown && system.String() != ""
}

// valid says the icon is one the dialog offers.
func (icon hostIcon) valid() bool {
	if icon < hostIconSystem {
		return true
	}
	_, ok := icon.system()
	return ok
}

func (icon hostIcon) String() string {
	if system, ok := icon.system(); ok {
		return system.String()
	}
	switch icon {
	case hostIconServer:
		return "server"
	case hostIconTerminal:
		return "terminal"
	case hostIconGlobe:
		return "globe"
	case hostIconKey:
		return "key"
	case hostIconDesktop:
		return "desktop"
	case hostIconSerial:
		return "serial"
	default:
		return "auto"
	}
}

func parseHostIcon(value string) (hostIcon, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "auto":
		return hostIconAuto, true
	case "server":
		return hostIconServer, true
	case "terminal":
		return hostIconTerminal, true
	case "globe":
		return hostIconGlobe, true
	case "key":
		return hostIconKey, true
	case "desktop":
		return hostIconDesktop, true
	case "serial":
		return hostIconSerial, true
	default:
		if system := sshconn.ParseRemoteSystem(value); system != sshconn.SystemUnknown {
			return hostIconOf(system), true
		}
		return hostIconAuto, false
	}
}

func parseHostTags(value string) ([]string, bool) {
	if strings.TrimSpace(value) == "" {
		return nil, true
	}
	parts := strings.Split(value, ",")
	tags := make([]string, 0, min(len(parts), maxHostTags))
	for _, part := range parts {
		tag := strings.TrimSpace(part)
		if tag == "" {
			continue
		}
		if len([]rune(tag)) > maxHostTagRunes {
			return nil, false
		}
		duplicate := false
		for _, existing := range tags {
			if strings.EqualFold(existing, tag) {
				duplicate = true
				break
			}
		}
		if !duplicate {
			tags = append(tags, tag)
			if len(tags) > maxHostTags {
				return nil, false
			}
		}
	}
	return tags, true
}

func normalizeHostTags(tags []string) ([]string, bool) {
	return parseHostTags(strings.Join(tags, ","))
}

func setHostTags(host *Host, tags []string) {
	host.Tags = strings.Join(tags, ", ")
}

func splitHostTags(host Host) []string {
	if host.Tags == "" {
		return nil
	}
	return strings.Split(host.Tags, ", ")
}

func formatHostTags(host Host) string {
	return host.Tags
}

func catalogIDFor(host Host) string {
	source := strings.ToLower(strings.TrimSpace(host.Address)) + "\x00" + strings.TrimSpace(host.User) + "\x00" + fmt.Sprint(host.Port)
	if !host.isSSH() {
		// SSH hosts keep the ids they always had; another protocol to the same
		// address is another host.
		source += "\x00" + host.transport().Protocol
		if host.Protocol == protocolFTP {
			source += "\x00" + string(host.FTPMode)
		}
	}
	digest := sha256.Sum256([]byte(source))
	return "host_" + hex.EncodeToString(digest[:12])
}

// uniqueCatalogID chooses a catalog ID no host in used holds, and records it
// there. It is for a host that has none yet, as when a file written before IDs
// existed is read: the ID is then made from where the host connects, so the same
// file gives the same ID every time. A host created now takes freshCatalogID.
func uniqueCatalogID(preferred string, host Host, used map[string]struct{}) string {
	base := strings.TrimSpace(preferred)
	if base == "" {
		base = catalogIDFor(host)
	}
	candidate := base
	for suffix := 2; ; suffix++ {
		if _, taken := used[candidate]; !taken {
			used[candidate] = struct{}{}
			return candidate
		}
		candidate = fmt.Sprintf("%s_%d", base, suffix)
	}
}

// freshCatalogID is the ID of a host that is being created: random, and recorded
// in used. It says nothing about the host, so it cannot collide with the ID that
// another device gives a different host with the same address, and it stays the
// host's own however the host is edited. Two devices that each add the same host
// end up with two IDs; mergeSameHosts brings them back to one.
func freshCatalogID(used map[string]struct{}) string {
	for {
		var random [12]byte
		if _, err := rand.Read(random[:]); err != nil {
			panic("workbench: no randomness for a catalog id: " + err.Error())
		}
		id := "host_" + hex.EncodeToString(random[:])
		if _, taken := used[id]; !taken {
			used[id] = struct{}{}
			return id
		}
	}
}

// hostMerge says that the host dropped was the same host as kept.
type hostMerge struct {
	dropped, kept Host
}

// mergeKey is what makes two hosts one host for mergeSameHosts: the destination,
// the name and the group, as in sameHost and sameHostGroup. The group is part of
// it so that a host the user keeps in two groups stays two hosts, while the same
// host added on two devices, filed alike, still folds to one.
type mergeKey struct {
	protocol       uint8
	terminal       uint8
	address        string
	user           string
	port           uint16
	viaSSH         bool
	localDirectory string
	localCommand   string
	label          string
	group          string
	vncAuthOnly    bool
}

func mergeKeyOf(host Host) mergeKey {
	key := mergeKey{protocol: uint8(host.Protocol), terminal: uint8(host.Terminal), address: host.Address, label: strings.ToLower(strings.TrimSpace(host.Label)), group: normalizeHostGroupPath(host.Group)}
	if host.isWSL() {
		key.address = strings.ToLower(key.address)
	}
	if host.Protocol != protocolSerial {
		key.user, key.port, key.viaSSH = host.User, host.Port, host.ViaSSH
	}
	if host.isLocalShell() {
		key.address, key.user, key.port, key.viaSSH = localStartupKey(host.Address), "", 0, false
		key.localDirectory, key.localCommand = localStartupKey(host.LocalDirectory), host.LoginCommand
	}
	if host.Protocol == protocolVNC {
		key.vncAuthOnly = host.VNCAuthOnly
	}
	return key
}

// mergeSameHosts folds hosts that are the same host (see sameHost) but have
// different IDs into one, and returns what it did. A host has no ID that two
// devices agree on before they have synced, so a host added on both appears
// twice when their records meet. The host with the smallest ID stays, which every
// device chooses alike, so each ends with the same one without talking to the
// other. The caller carries secrets and references to the host that stays.
func mergeSameHosts(hosts []Host) ([]Host, []hostMerge) {
	first := make(map[mergeKey]int, len(hosts))
	var merges []hostMerge
	drop := make([]bool, len(hosts))
	for index, host := range hosts {
		key := mergeKeyOf(host)
		other, seen := first[key]
		if !seen {
			first[key] = index
			continue
		}
		if hosts[other].CatalogID == host.CatalogID {
			continue // one record twice is not two hosts to fold
		}
		if host.CatalogID < hosts[other].CatalogID {
			merges = append(merges, hostMerge{dropped: hosts[other], kept: host})
			drop[other], first[key] = true, index
		} else {
			merges = append(merges, hostMerge{dropped: host, kept: hosts[other]})
			drop[index] = true
		}
	}
	if len(merges) == 0 {
		return hosts, nil
	}
	kept := hosts[:0:0]
	for index, host := range hosts {
		if !drop[index] {
			kept = append(kept, host)
		}
	}
	return kept, merges
}

type hostGroup struct {
	Name     string
	Label    string
	Depth    uint8
	Expanded bool
	Explicit bool
	Pinned   bool
	Order    int
	// HostGap is how many hosts filed directly in the same parent come before
	// this group when the hosts page mixes groups and hosts in one manual order
	// (see appendHostTreeRows). Zero keeps the group above those hosts, which is
	// the tree's folders-before-files default; a drop between hosts sets it. It
	// has no effect on the folders-before-files order other callers use, and a
	// pinned group is always above the hosts whatever it holds.
	HostGap int
	Count   string // "(3)": how many hosts, after the name
	Digits  string // how many hosts, alone, for the filter chip
}

type hostTreeRowKind uint8

const (
	hostTreeGroup hostTreeRowKind = iota
	hostTreeHost
)

type hostTreeRow struct {
	Kind       hostTreeRowKind
	GroupIndex int
	HostIndex  int
	Depth      uint8
}

func (state *State) refreshHostGroups() {
	previous := make(map[string]hostGroup, len(state.hostGroups))
	for _, group := range state.hostGroups {
		previous[group.Name] = group
	}
	groups := make([]hostGroup, 0, len(previous))
	byName := make(map[string]hostGroup, len(previous))
	add := func(path string) {
		for {
			if _, exists := byName[path]; exists {
				return
			}
			group, known := previous[path]
			if !known {
				group.Expanded = true
			}
			group.Name = path
			groups = append(groups, group)
			byName[path] = group
			parent := hostGroupParent(path)
			if parent == "" {
				return
			}
			path = parent
		}
	}
	for _, group := range state.hostGroups {
		if group.Explicit {
			add(group.Name)
		}
	}
	counts := make(map[string]int, len(previous))
	for i := range state.hosts {
		path := strings.TrimSpace(state.hosts[i].Group)
		add(path)
		for ancestor := range hostGroupAncestors(path) {
			counts[ancestor]++
		}
	}
	state.hostGroups = groups
	collator := state.hostNameCollator()
	sort.Slice(state.hostGroups, func(left, right int) bool {
		if state.hostOrder != hostOrderManual {
			return hostGroupLess(collator, state.hostGroups[left].Name, state.hostGroups[right].Name)
		}
		return orderedHostGroupLess(collator, state.hostGroups[left].Name, state.hostGroups[right].Name, byName)
	})
	for index := range state.hostGroups {
		group := &state.hostGroups[index]
		group.Label = hostGroupLeaf(group.Name)
		group.Depth = uint8(min(strings.Count(group.Name, "/"), 12))
		group.Digits = strconv.Itoa(counts[group.Name])
		state.hostGroups[index].Count = "(" + state.hostGroups[index].Digits + ")"
	}
	state.hostTotalDigits = strconv.Itoa(len(state.hosts))
	if state.hostFilterOn && state.hostGroupIndex(state.hostFilter) < 0 {
		state.hostFilterOn = false
	}
	state.rebuildHostTreeRows()
	state.refreshHostSelection()
}

func hostGroupLeaf(path string) string {
	return path[strings.LastIndex(path, "/")+1:]
}

// normalizeHostGroupPath is the one form a group path is kept in: its folder
// names, in order, joined with "/". A path written with spaces around the
// separators names the same folders, so it reads as one group rather than as a
// second group beside it — which is what an import that spelled the separator
// " / " left behind.
func normalizeHostGroupPath(path string) string {
	if !strings.Contains(path, "/") {
		return strings.TrimSpace(path)
	}
	// A stored host's path is already in this form, and the panel asks about
	// every host on each paint of an open menu, so answer without allocating.
	if hostGroupPathIsNormal(path) {
		return path
	}
	segments := make([]string, 0, 4)
	for _, segment := range strings.Split(path, "/") {
		if segment = strings.TrimSpace(segment); segment != "" {
			segments = append(segments, segment)
		}
	}
	return strings.Join(segments, "/")
}

// hostGroupPathIsNormal reports whether every folder name of a path holding
// "/" is non-empty and has no space around it.
func hostGroupPathIsNormal(path string) bool {
	for rest, more := path, true; more; {
		var segment string
		segment, rest, more = strings.Cut(rest, "/")
		if segment == "" || strings.TrimSpace(segment) != segment {
			return false
		}
	}
	return true
}

// hostGroupAncestors includes the host's own folder. The unnamed bucket is
// visited only for an ungrouped host, never as an ancestor of a named one.
func hostGroupAncestors(path string) func(func(string) bool) {
	return func(yield func(string) bool) {
		for yield(path) {
			path = hostGroupParent(path)
			if path == "" {
				return
			}
		}
	}
}

func hostGroupWithin(path, parent string) bool {
	return path == parent || parent != "" && strings.HasPrefix(path, parent+"/")
}

// hostGroupIsBucket reports whether a path names the unnamed bucket, the row
// that stands for the hosts filed under no folder. The bucket is not a group
// the user made: it is not counted as one, no action renames or moves it, and
// the trees that list the groups alone leave it out. Only a view that lists the
// hosts themselves keeps it, because it is where the ungrouped hosts live.
func hostGroupIsBucket(name string) bool {
	return strings.TrimSpace(name) == ""
}

// Compare one segment at a time so punctuation in a sibling cannot split a subtree.
func hostGroupLess(collator *collation.Collator, left, right string) bool {
	for {
		l, lrest, lmore := strings.Cut(left, "/")
		r, rrest, rmore := strings.Cut(right, "/")
		if order := collator.Compare(l, r); order != 0 {
			return order < 0
		}
		// Names that collate the same still need one fixed order.
		if l != r {
			return l < r
		}
		if !lmore || !rmore {
			return !lmore && rmore
		}
		left, right = lrest, rrest
	}
}

func (state *State) hostGroupIndex(name string) int {
	for index, group := range state.hostGroups {
		if group.Name == name {
			return index
		}
	}
	return -1
}

// namedHostGroups is how many groups the user has made; the unnamed bucket is
// not one of them.
func (state *State) namedHostGroups() int {
	named := 0
	for _, group := range state.hostGroups {
		if !hostGroupIsBucket(group.Name) {
			named++
		}
	}
	return named
}

// hasHostFilter is whether the row of group chips is offered: only once there
// is a group to choose.
func (state *State) hasHostFilter() bool { return state.namedHostGroups() > 0 }

// hostsFlat is whether the list has no group headers: a selected leaf group's
// name is already on its chip, but its child groups still need their headers.
func (state *State) hostsFlat() bool {
	if !state.hostFilterOn {
		return state.namedHostGroups() == 0
	}
	for _, group := range state.hostGroups {
		if group.Name != state.hostFilter && hostGroupWithin(group.Name, state.hostFilter) {
			return false
		}
	}
	return true
}

// setHostFilter shows every group (on false) or only the named one. What was
// checked is let go, so no action reaches a host that is out of sight.
func (state *State) setHostFilter(on bool, group string) {
	state.hostFilterOn, state.hostFilter = on, group
	state.hostFilterMenu = false
	state.hostSelections = state.hostSelections[:0]
	state.refreshHostSelection()
	state.hostsScroll = 0
	if state.hostSide.open {
		state.revealHostFilterGroup()
	}
	state.rebuildHostTreeRows()
}

// revealHostFilterGroup opens the groups above the chosen one in the tree, so it
// shows the row that is selected after a filter was set from the chips or from
// another view. The tree's folds are its own: the list beside it keeps the
// groups it had open.
func (state *State) revealHostFilterGroup() {
	if !state.hostFilterOn || state.hostFilter == "" {
		return
	}
	changed := false
	for path := hostGroupParent(state.hostFilter); path != ""; path = hostGroupParent(path) {
		if state.hostSide.folded[path] {
			delete(state.hostSide.folded, path)
			changed = true
		}
	}
	if changed {
		state.rebuildHostSideRows()
	}
}

// inHostFilter is whether a host belongs to what the chips currently show.
func (state *State) inHostFilter(host Host) bool {
	return !state.hostFilterOn || hostGroupWithin(strings.TrimSpace(host.Group), state.hostFilter)
}

// hostTreeIndex is built for one set of search results. The navigation
// tree and the mixed list share membership, but keep independent folds.
type hostTreeIndex struct {
	byName map[string]int
	levels []hostTreeLevel
}
type hostTreeLevel struct {
	children, hosts []int
	shown           bool
}

func (state *State) indexHostTree(visible []int, search *hostSearchGroups) hostTreeIndex {
	idx := hostTreeIndex{byName: make(map[string]int, len(state.hostGroups)+1), levels: make([]hostTreeLevel, len(state.hostGroups)+1)}
	// The top level exists even when there are no ungrouped hosts.
	idx.byName[""] = len(state.hostGroups)
	for i, g := range state.hostGroups {
		idx.byName[g.Name] = i
	}
	show := func(path string) {
		for name := range hostGroupAncestors(path) {
			if i, ok := idx.byName[name]; ok {
				if idx.levels[i].shown {
					break
				}
				idx.levels[i].shown = true
			}
		}
	}
	for _, i := range visible {
		if i < 0 || i >= len(state.hosts) {
			continue
		}
		path := normalizeHostGroupPath(state.hosts[i].Group)
		if gi, ok := idx.byName[path]; ok {
			level := &idx.levels[gi]
			level.hosts = append(level.hosts, i)
			if !level.shown {
				show(path)
			}
		}
	}
	for i, g := range state.hostGroups {
		if g.Explicit && (search == nil || !search.filtered() && (len(search.words) == 0 || matchesSearchWords(strings.ToLower(g.Name), search.words))) {
			show(g.Name)
		}
		if !hostGroupIsBucket(g.Name) {
			if parent, ok := idx.byName[hostGroupParent(g.Name)]; ok {
				level := &idx.levels[parent]
				level.children = append(level.children, i)
			}
		}
	}
	return idx
}

func (state *State) rebuildHostTreeRows() {
	idx := state.indexHostTree(state.visible, &state.hostSearchGroups)
	state.hostTreeRows = state.appendIndexedHostRows(state.hostTreeRows[:0], idx, state.hostsFlat(), state.hostFilterOn, state.hostFilter, state.hostSearchGroups.expanded, true)
	state.buildHostSideRows(idx)
	state.hostsPanel.stale = true
}

// appendHostTreeRows lists the group hierarchy over the hosts in visible. flat
// leaves the group headers out; filterOn narrows the tree to the group named
// filter, whose own header is not listed; open says whether a group shows what
// is inside it. The separate navigation tree walks the same index directly.
//
// mixed is the hosts page's Finder-style order: at every level the groups filed
// there and the hosts filed directly there share one order instead of the tree's
// folders-before-files rule, and the unnamed 「主机」 bucket is transparent so its
// ungrouped hosts are ordered among the top-level groups. The manual order places
// each group at the gap group.HostGap names (how many of the level's hosts come
// before it); the name order mixes the two by display name. A pinned group stays
// above the hosts. The session panel and keychain pass false and keep the
// tree's folders-before-files order and the bucket.
func (state *State) appendHostTreeRows(rows []hostTreeRow, visible []int, search *hostSearchGroups, flat, filterOn bool, filter string, open func(hostGroup) bool, mixed bool) []hostTreeRow {
	return state.appendIndexedHostRows(rows, state.indexHostTree(visible, search), flat, filterOn, filter, open, mixed)
}

func (state *State) appendIndexedHostRows(rows []hostTreeRow, idx hostTreeIndex, flat, filterOn bool, filter string, open func(hostGroup) bool, mixed bool) []hostTreeRow {
	filterDepth := 0
	if filterOn {
		if index := state.hostGroupIndex(filter); index >= 0 {
			filterDepth = int(state.hostGroups[index].Depth) + 1
		}
	}
	inFilter := func(name string) bool {
		return !filterOn || hostGroupWithin(name, filter)
	}
	// item is one entry of a level: a group filed there (gi >= 0) or a host
	// filed directly there (hi >= 0, an index into state.hosts).
	type item struct{ gi, hi int }
	depthOf := func(parentDepth int) uint8 {
		if flat {
			return 0
		}
		return uint8(max(0, parentDepth+1-filterDepth))
	}
	emitHost := func(groupIndex, hostIndex, parentDepth int) {
		rows = append(rows, hostTreeRow{Kind: hostTreeHost, GroupIndex: groupIndex, HostIndex: hostIndex, Depth: depthOf(parentDepth)})
	}
	var appendGroup func(groupIndex int)
	// appendLevel emits the children of parent in one order: the groups whose
	// parent is parent and the hosts whose group is parent. Mixed, the two are
	// interleaved; otherwise every group's whole subtree comes before the hosts.
	appendLevel := func(parent string, parentDepth int) {
		groupIndex := idx.byName[parent]
		level := idx.levels[groupIndex]
		children, hosts := level.children, level.hosts
		if groupIndex == len(state.hostGroups) {
			groupIndex = -1
		}
		if !mixed || state.hostOrder != hostOrderName {
			// Host order is already correct. Merge just the folders into their gaps.
			if mixed && state.hostOrder == hostOrderManual && len(children) > 1 {
				children = append([]int(nil), children...)
				sort.SliceStable(children, func(i, j int) bool { return state.hostGroupHostGap(children[i]) < state.hostGroupHostGap(children[j]) })
			}
			next := 0
			for _, gi := range children {
				if mixed && state.hostOrder == hostOrderManual {
					gap := min(len(hosts), state.hostGroupHostGap(gi))
					for next < gap {
						emitHost(groupIndex, hosts[next], parentDepth)
						next++
					}
				}
				appendGroup(gi)
			}
			for _, hi := range hosts[next:] {
				emitHost(groupIndex, hi, parentDepth)
			}
			return
		}
		items := make([]item, 0, len(children)+len(hosts))
		for _, gi := range children {
			items = append(items, item{gi: gi, hi: -1})
		}
		for _, hi := range hosts {
			items = append(items, item{gi: -1, hi: hi})
		}
		collator := state.hostNameCollator()
		label := func(it item) string {
			if it.gi >= 0 {
				return state.hostGroups[it.gi].Label
			}
			return state.hosts[it.hi].Label
		}
		sort.SliceStable(items, func(a, b int) bool {
			if order := collator.Compare(label(items[a]), label(items[b])); order != 0 {
				return order < 0
			}
			return label(items[a]) < label(items[b])
		})
		for _, it := range items {
			if it.gi >= 0 {
				appendGroup(it.gi)
				continue
			}
			emitHost(groupIndex, it.hi, parentDepth)
		}
	}
	appendGroup = func(groupIndex int) {
		group := state.hostGroups[groupIndex]
		if !idx.levels[groupIndex].shown {
			return
		}
		selected := filterOn && group.Name == filter
		if !flat && !selected {
			rows = append(rows, hostTreeRow{Kind: hostTreeGroup, GroupIndex: groupIndex, HostIndex: -1, Depth: uint8(max(0, int(group.Depth)-filterDepth))})
		}
		if !flat && !selected && !open(group) {
			return
		}
		if hostGroupIsBucket(group.Name) {
			// The unnamed bucket is no one's parent: its hosts are the level's own.
			for _, hostIndex := range idx.levels[groupIndex].hosts {
				emitHost(groupIndex, hostIndex, int(group.Depth))
			}
			return
		}
		appendLevel(group.Name, int(group.Depth))
	}
	// The full hosts list mixes top-level groups with ungrouped hosts. A filtered
	// list starts at the selected group and uses the same ordering within it.
	if mixed && !filterOn {
		appendLevel("", -1)
		return rows
	}
	for groupIndex, group := range state.hostGroups {
		if !inFilter(group.Name) {
			continue
		}
		// A group whose parent is listed is reached from that parent's subtree.
		if parent := hostGroupParent(group.Name); parent != "" && inFilter(parent) {
			continue
		}
		appendGroup(groupIndex)
	}
	return rows
}

// hostGroupHostGap is the gap a group is ordered at: a pinned group is pinned
// above the hosts, and a negative stored gap (only reachable by hand-editing the
// file) is treated as the default above-host position.
func (state *State) hostGroupHostGap(groupIndex int) int {
	if groupIndex < 0 || groupIndex >= len(state.hostGroups) {
		return 0
	}
	group := state.hostGroups[groupIndex]
	if group.Pinned || group.HostGap < 0 {
		return 0
	}
	return group.HostGap
}

// Each search field keeps its own folded paths. A new query reveals all of
// its matches, including those inside groups normally folded in the catalog.
type hostSearchGroups struct {
	query         string
	words         []string
	kind          hostConnectionType
	tag           string
	connectedOnly bool
	exact         bool
	folded        map[string]bool
}

func (search *hostSearchGroups) setExact(exact bool) {
	search.exact = exact
}

func (search *hostSearchGroups) setConnectedOnly(connectedOnly bool) {
	if search.connectedOnly == connectedOnly {
		return
	}
	search.connectedOnly = connectedOnly
	search.folded = nil
}

func (search *hostSearchGroups) setQuery(query string, kind hostConnectionType, tag string) {
	query = strings.TrimSpace(strings.ToLower(query))
	if search.query != query || search.kind != kind || !strings.EqualFold(search.tag, tag) {
		search.query, search.kind, search.tag, search.folded = query, kind, tag, nil
		search.words = strings.Fields(query)
	}
}

func (search *hostSearchGroups) matches(host Host) bool {
	return search.kind.matches(host) && matchesHostTag(host.Tags, search.tag) &&
		(len(search.words) == 0 || matchesHostWithMode(host, search.words, search.exact))
}

func (search *hostSearchGroups) expanded(group hostGroup) bool {
	if !search.active() {
		return group.Expanded
	}
	return !search.folded[group.Name]
}

func (search *hostSearchGroups) active() bool {
	return search.query != "" || search.filtered()
}

func (search *hostSearchGroups) filtered() bool {
	return search.kind != connectionAll || search.tag != "" || search.connectedOnly
}

// A text search keeps its matches visible. Other filters keep their own folds.
func (search *hostSearchGroups) filteredFolds() bool {
	return search.filtered() && search.query == ""
}

func (state *State) toggleHostGroup(index int) {
	state.toggleHostGroupForSearch(index, &state.hostSearchGroups)
}

func (state *State) toggleHostGroupForSearch(index int, search *hostSearchGroups) {
	if index < 0 || index >= len(state.hostGroups) {
		return
	}
	group := &state.hostGroups[index]
	if search.active() {
		if search.folded == nil {
			search.folded = make(map[string]bool)
		}
		search.folded[group.Name] = !search.folded[group.Name]
		state.rebuildHostTreeRows()
		return
	}
	group.Expanded = !group.Expanded
	state.rebuildHostTreeRows()
	state.saveNavigation()
}

func (state *State) hostGroupLabel(group hostGroup) string {
	if hostGroupIsBucket(group.Name) {
		return state.messages.HostGroupDefault
	}
	return group.Name
}
