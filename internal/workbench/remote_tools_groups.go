package workbench

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"motty/internal/i18n"
	"motty/internal/remotetools"

	"github.com/vivaui/viva/components"
)

// containerChildRowPrefix marks a container row shown under the resource that
// uses it. The key carries the tab and the resource too, so a container built
// from an image and mounted to a volume is three distinct rows.
const containerChildRowPrefix = "container-child:"

// resourceGroupKey scopes the fold state to the tab: a volume may share a name
// with a network, and both lists keep their own fold.
func (state *State) resourceGroupKey(key string) string {
	return strconv.Itoa(int(state.remote.tab)) + ":" + key
}

func containerChildKey(tab remoteTab, resourceKey, containerID string) string {
	return containerChildRowPrefix + strconv.Itoa(int(tab)) + ":" + resourceKey + ":" + containerID
}

func shortContainerID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// resourceGroupRowCells is the resource's own line: what the listing printed.
func resourceGroupRowCells(resource remotetools.Resource) [remoteMaxColumns]string {
	var cells [remoteMaxColumns]string
	copy(cells[:], resource.Cells)
	return cells
}

// containerChildRow is one container that uses a resource. The row is read as
// one line: its cells carry the facts for search and assistive reading, and the
// painter lays them out in order of importance.
func containerChildRow(tab remoteTab, resourceKey, resourceName string, member remotetools.Member, last bool, m i18n.ToolsMessages) remoteRow {
	name := member.Name
	if name == "" {
		name = member.Container.Name
	}
	if name == "" {
		name = shortContainerID(member.ID)
	}
	shortID := shortContainerID(member.ID)
	containerState, image, ports := "", "", ""
	if member.Listed {
		containerState = member.Container.State
		image = member.Container.Image
		ports = member.Container.Ports
	}
	row := remoteRow{
		key:         containerChildKey(tab, resourceKey, member.ID),
		kind:        remoteRowContainerChild,
		parentKey:   resourceKey,
		containerID: member.ID,
		state:       containerState,
		health:      remoteContainerHealth(member.Container.Status),
		ports:       ports,
		service:     member.Container.ComposeService,
		shortID:     shortID,
		ipv4:        member.IPv4,
		ipv6:        member.IPv6,
		mac:         member.MAC,
		listed:      member.Listed,
		isLastChild: last,
		raw:         [remoteMaxColumns]string{1: containerState},
	}
	if tab == remoteNetworks && resourceName != "" {
		// The row hangs under the network, and the port tip names the networks a
		// container is on, as the container tab's own does.
		row.networks = resourceName
	}
	stateText := remoteContainerStateText(containerState, m)
	switch tab {
	case remoteImages:
		row.cells = [remoteMaxColumns]string{name, stateText, shortID, ports, image, member.Container.ComposeService}
	default:
		row.cells = [remoteMaxColumns]string{name, stateText, member.IPv4, member.MAC, image, ports}
	}
	return row
}

// resourceRowMatchesQuery reports whether the resource's own line answers the
// query: its name, subnet, driver, size and so on.
func resourceRowMatchesQuery(cells [remoteMaxColumns]string, query string) bool {
	for _, cell := range cells {
		if strings.Contains(strings.ToLower(cell), query) {
			return true
		}
	}
	return false
}

// memberMatchesQuery reports whether one container answers the query.
func memberMatchesQuery(member remotetools.Member, query string) bool {
	for _, value := range []string{
		member.Name, member.ID, member.IPv4, member.IPv6, member.MAC,
		member.Container.Name, member.Container.Image, member.Container.State,
		member.Container.Status, member.Container.Ports,
		member.Container.ComposeProject, member.Container.ComposeService,
	} {
		if value != "" && strings.Contains(strings.ToLower(value), query) {
			return true
		}
	}
	return false
}

// groupState is the badge a group row shows: every member running, some of
// them, or none. The words are the Compose tree's own.
func groupState(running, total int) string {
	switch {
	case total > 0 && running == total:
		return "all"
	case running > 0:
		return "partial"
	}
	return "stopped"
}

// groupUsageLabel is the status a resource group's usage column reads: the
// running summary Compose shows, with the count of the containers using the
// resource, or the unused label when nothing uses it.
func (state *State) groupUsageLabel(record *remoteRow) string {
	m := state.messages.Tools
	if record.memberCount == 0 {
		return m.RemoteUnused
	}
	switch record.state {
	case "all":
		return fmt.Sprintf(m.RemoteGroupAllRunningFmt, record.runningCount, record.memberCount)
	case "partial":
		return fmt.Sprintf(m.RemoteGroupPartialRunningFmt, record.runningCount, record.memberCount)
	}
	return fmt.Sprintf(m.RemoteGroupStoppedFmt, record.memberCount)
}

// groupsView returns the groups the rows are built from, rebuilding them from
// the plain listing when a read did not produce groups.
func (state *State) groupsView() []remotetools.ResourceGroup {
	view := &state.remote
	if len(view.resourceGroups) > 0 {
		return view.resourceGroups
	}
	if len(view.resources) == 0 {
		return nil
	}
	switch view.tab {
	case remoteNetworks:
		return remotetools.BuildNetworkGroups(remotetools.NetworkInventory{Networks: view.resources}, view.containers)
	case remoteImages:
		return remotetools.BuildImageGroups(view.resources, view.containers)
	}
	return nil
}

// sortedResourceGroups orders the resources by the header the user last chose.
// The members are never sorted on their own: a container stays under the
// resource that uses it, in the order the read put it.
func (state *State) sortedResourceGroups() []remotetools.ResourceGroup {
	groups := state.groupsView()
	view := &state.remote
	order := view.tableSort()
	if order.Direction == components.TableSortNone || order.Column < 0 ||
		order.Column >= remoteColumnCounts[view.tab] {
		return groups
	}
	column := order.Column
	numeric := view.tab == remoteImages && (column == 2 || column == 3 || column == 4)
	if view.tab == remoteNetworks && column == 2 {
		numeric = true
	}
	// The same columns the table sorts by, read off the resource's own line:
	// sizes and ages are numbers, usage is a flag.
	value := func(group remotetools.ResourceGroup) (string, float64, bool) {
		resource := group.Resource
		resourceColumn := column
		if view.tab == remoteNetworks {
			if column == 2 {
				// The usage cell is derived from the containers, not the listing:
				// an unused network sorts below one whose containers stopped,
				// below a partly running one, below one whose containers all run.
				running := 0
				for _, member := range group.Members {
					if member.Container.Running() {
						running++
					}
				}
				row := remoteRow{memberCount: len(group.Members), runningCount: running, state: groupState(running, len(group.Members))}
				rank := float64(0)
				switch row.state {
				case "stopped":
					rank = 1
				case "partial":
					rank = 2
				case "all":
					rank = 3
				}
				return strings.ToLower(state.groupUsageLabel(&row)), rank, true
			}
			if column > 2 {
				resourceColumn = column - 1
			}
		}
		if resourceColumn >= len(resource.Cells) {
			return "", 0, false
		}
		cell := resource.Cells[resourceColumn]
		text := strings.ToLower(strings.TrimSpace(cell))
		valid := text != "" && text != "-" && text != "--" && text != "—" &&
			text != "n/a" && text != "<none>"
		if !numeric {
			return text, 0, valid
		}
		switch column {
		case 2:
			number, ok := remoteSizeBytes(cell)
			return text, number, ok
		case 3:
			number, ok := remoteCreatedAge(cell)
			return text, -number, ok // chronological order: oldest first
		case 4:
			if resource.InUse {
				return text, 1, true
			}
			return text, 0, true
		}
		return text, 0, valid
	}
	sorted := append([]remotetools.ResourceGroup(nil), groups...)
	slices.SortStableFunc(sorted, func(a, b remotetools.ResourceGroup) int {
		aText, aNumber, aValid := value(a)
		bText, bNumber, bValid := value(b)
		if aValid != bValid {
			if aValid {
				return -1
			}
			return 1
		}
		result := strings.Compare(aText, bText)
		if numeric && aValid {
			result = cmp.Compare(aNumber, bNumber)
		}
		if order.Direction == components.TableSortDescending {
			result = -result
		}
		if result == 0 {
			return strings.Compare(a.Resource.Key, b.Resource.Key)
		}
		return result
	})
	return sorted
}

// setAllResourceGroupsExpanded folds every resource with members open or shut.
func (state *State) setAllResourceGroupsExpanded(expanded bool) {
	state.ensureRemoteMaps()
	view := &state.remote
	for _, group := range state.groupsView() {
		if len(group.Members) == 0 {
			continue
		}
		view.resourceExpanded[state.resourceGroupKey(group.Resource.Key)] = expanded
	}
	state.rebuildRemoteRows()
}

// selectedGroupChildContainer resolves the container row the user selected
// under a resource to the container the actions address.
func (state *State) selectedGroupChildContainer() (remotetools.Container, bool) {
	if !state.remote.tab.hasContainerGroups() {
		return remotetools.Container{}, false
	}
	for _, row := range state.remote.rows {
		if row.key != state.remote.selected || row.kind != remoteRowContainerChild || row.containerID == "" {
			continue
		}
		for _, container := range state.remote.containers {
			// The inspect keys an endpoint by the whole ID, the listing by the
			// short one.
			if container.ID != "" &&
				(strings.HasPrefix(container.ID, row.containerID) || strings.HasPrefix(row.containerID, container.ID)) {
				return container, true
			}
		}
	}
	return remotetools.Container{}, false
}

// containerRowKey is the row key an action on a container holds its selection
// on. A container listed under a resource keeps the member row's key, which is
// what the terminal action checks before it types the command.
func (state *State) containerRowKey(containerID string) string {
	if !state.remote.tab.hasContainerGroups() || containerID == "" {
		return remoteContainerRowKey(state.remote.tab, containerID)
	}
	fallback := ""
	for _, row := range state.remote.rows {
		if row.kind != remoteRowContainerChild || row.containerID == "" {
			continue
		}
		if !strings.HasPrefix(row.containerID, containerID) && !strings.HasPrefix(containerID, row.containerID) {
			continue
		}
		if row.key == state.remote.selected {
			return row.key
		}
		if fallback == "" {
			fallback = row.key
		}
	}
	if fallback != "" {
		return fallback
	}
	return remoteContainerRowKey(state.remote.tab, containerID)
}
