package remotetools

import (
	"context"
	"sort"
	"strings"
)

// maxGroupMembers bounds the containers one resource shows. A resource used by
// more containers than this is truncated like every other listing here.
const maxGroupMembers = 200

// Member is one container that uses a resource: attached to a network or built
// from an image. Container is the line `docker ps -a` printed for it, and
// Listed says whether that line was found.
type Member struct {
	ID        string
	Name      string
	IPv4      string // network: address without the prefix length
	IPv6      string
	MAC       string
	Container Container
	Listed    bool
}

// ResourceGroup is one resource and the containers that use it.
type ResourceGroup struct {
	Resource Resource
	Members  []Member
}

// NetworkInventory is what the networks tab reads in two commands: the listing
// and one inspect for the subnets and the containers on each network.
type NetworkInventory struct {
	Networks  []Resource
	Endpoints map[string][]Member // key: the network's listing key
}

// networkEndpoint is one container's endpoint as an inspect document reports
// it. Docker fills the address fields; Podman reports them under Interfaces.
type networkEndpoint struct {
	Name        string                              `json:"name"`
	IPv4Address string                              `json:"ipv4address"`
	IPv6Address string                              `json:"ipv6address"`
	MacAddress  string                              `json:"macaddress"`
	Interfaces  map[string]networkEndpointInterface `json:"interfaces"`
}

type networkEndpointInterface struct {
	Subnets []networkEndpointSubnet `json:"subnets"`
}

type networkEndpointSubnet struct {
	IPNet string `json:"ipnet"`
}

// ReadNetworks lists the networks and reads the one inspect that carries both
// each row's subnet and the containers attached to it. An inspect that fails or
// answers in a shape this package does not know leaves both empty; the listing
// still stands, as it did when the subnet was the only thing read here.
func ReadNetworks(ctx context.Context, runner Runner) (NetworkInventory, error) {
	list, _, err := listResources(ctx, runner, Networks)
	if err != nil {
		return NetworkInventory{}, err
	}
	if len(list) == 0 {
		return NetworkInventory{}, nil
	}
	reports := inspectNetworks(ctx, runner, networkIDs(list))
	fillNetworkSubnets(list, reports)
	return NetworkInventory{Networks: list, Endpoints: networkEndpoints(reports, list)}, nil
}

// networkEndpoints keys each network's members by the name, full ID and short
// ID an inspect and a listing may each use, then keeps the ones the listing
// actually showed.
func networkEndpoints(reports []networkInspectReport, list []Resource) map[string][]Member {
	byKey := make(map[string][]Member, len(reports)*2)
	for _, report := range reports {
		members := networkMembersOf(report)
		if len(members) == 0 {
			continue
		}
		if report.Name != "" {
			byKey[report.Name] = members
		}
		if report.ID == "" {
			continue
		}
		byKey[report.ID] = members
		if len(report.ID) > networkShortIDLength {
			byKey[report.ID[:networkShortIDLength]] = members
		}
	}
	if len(byKey) == 0 {
		return nil
	}
	endpoints := make(map[string][]Member, len(list))
	for _, network := range list {
		if members := byKey[network.Key]; len(members) > 0 {
			endpoints[network.Key] = members
		}
	}
	return endpoints
}

// networkMembersOf reads one report's endpoints. The order the JSON object
// gives is not stable, so they are sorted by name before they reach a table.
func networkMembersOf(report networkInspectReport) []Member {
	if len(report.Containers) == 0 {
		return nil
	}
	members := make([]Member, 0, min(len(report.Containers), maxGroupMembers))
	for id, endpoint := range report.Containers {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		member := Member{
			ID:   id,
			Name: strings.TrimSpace(endpoint.Name),
			IPv4: addressOnly(endpoint.IPv4Address),
			IPv6: addressOnly(endpoint.IPv6Address),
			MAC:  strings.TrimSpace(endpoint.MacAddress),
		}
		if member.IPv4 == "" && member.IPv6 == "" {
			member.IPv4, member.IPv6 = endpointInterfaceAddresses(endpoint)
		}
		members = append(members, member)
	}
	sortMembers(members)
	return members
}

// endpointInterfaceAddresses reads the addresses Podman reports per interface,
// in interface-name order so a refresh paints the same member.
func endpointInterfaceAddresses(endpoint networkEndpoint) (ipv4, ipv6 string) {
	names := make([]string, 0, len(endpoint.Interfaces))
	for name := range endpoint.Interfaces {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		for _, subnet := range endpoint.Interfaces[name].Subnets {
			address := addressOnly(subnet.IPNet)
			if address == "" {
				continue
			}
			if strings.Contains(address, ":") {
				if ipv6 == "" {
					ipv6 = address
				}
				continue
			}
			if ipv4 == "" {
				ipv4 = address
			}
		}
	}
	return ipv4, ipv6
}

// addressOnly drops the prefix length an endpoint address carries, so the
// table shows 172.18.0.2 rather than 172.18.0.2/16.
func addressOnly(value string) string {
	value = strings.TrimSpace(value)
	if address, _, found := strings.Cut(value, "/"); found {
		value = address
	}
	return value
}

// BuildNetworkGroups pairs every network with its members, joined to the
// container table's lines so each member can show its image, state and ports.
func BuildNetworkGroups(inventory NetworkInventory, containers []Container) []ResourceGroup {
	groups := make([]ResourceGroup, 0, len(inventory.Networks))
	for _, network := range inventory.Networks {
		members := make([]Member, 0, len(inventory.Endpoints[network.Key]))
		for _, member := range inventory.Endpoints[network.Key] {
			member.Container, member.Listed = matchContainer(containers, member.ID)
			if member.Name == "" {
				member.Name = member.Container.Name
			}
			members = append(members, member)
		}
		sortMembers(members)
		if len(members) > maxGroupMembers {
			members = members[:maxGroupMembers]
		}
		groups = append(groups, ResourceGroup{Resource: network, Members: members})
	}
	return groups
}

// BuildImageGroups pairs every image with the containers whose reference names
// it. `docker ps` prints the reference a container was started from, so a tag
// that now points at other layers cannot be told apart; an untagged image is
// matched by the ID the containers still carry.
func BuildImageGroups(images []Resource, containers []Container) []ResourceGroup {
	groups := make([]ResourceGroup, 0, len(images))
	for _, image := range images {
		members := make([]Member, 0, 4)
		reference := ""
		if len(image.Cells) > 0 && !image.Dangling {
			reference = normalizeImageReference(image.Cells[0])
		}
		for _, container := range containers {
			matched := false
			if reference != "" {
				matched = normalizeImageReference(container.Image) == reference
			} else {
				matched = sameImageID(container.Image, image.Key)
			}
			if !matched {
				continue
			}
			members = append(members, listedMember(container))
		}
		sortMembers(members)
		groups = append(groups, ResourceGroup{Resource: image, Members: members})
	}
	return groups
}

// normalizeImageReference adds the tag `docker ps` leaves out, so "nginx" and
// "nginx:latest" compare equal. A digest-pinned reference keeps its digest: two
// digests of one repository are different images, and a container started by
// digest names the digest it runs.
func normalizeImageReference(reference string) string {
	reference = strings.TrimSpace(reference)
	if reference == "" || reference == "<none>" || reference == "<none>:<none>" {
		return ""
	}
	if strings.Contains(reference, "@") {
		return reference
	}
	slash := strings.LastIndex(reference, "/")
	if colon := strings.LastIndex(reference, ":"); colon < 0 || colon < slash {
		reference += ":latest"
	}
	return reference
}

// sameImageID matches a container that still references an untagged image by
// its ID.
func sameImageID(containerReference, imageKey string) bool {
	id := strings.TrimPrefix(strings.TrimSpace(imageKey), "sha256:")
	if id == "" {
		return false
	}
	reference := strings.TrimPrefix(strings.TrimSpace(containerReference), "sha256:")
	return reference != "" && strings.HasPrefix(reference, id[:min(12, len(id))])
}

// listedMember is a container line as a group member.
func listedMember(container Container) Member {
	return Member{ID: container.ID, Name: container.Name, Container: container, Listed: true}
}

// matchContainer finds a listing line by the ID either side printed: an inspect
// keeps the whole ID, a listing the short form.
func matchContainer(containers []Container, id string) (Container, bool) {
	if id == "" {
		return Container{}, false
	}
	for _, container := range containers {
		if container.ID == "" {
			continue
		}
		if strings.HasPrefix(container.ID, id) || strings.HasPrefix(id, container.ID) {
			return container, true
		}
	}
	return Container{}, false
}

// sortMembers puts running containers first, then names, so a refresh paints
// the same tree in the same order.
func sortMembers(members []Member) {
	sort.SliceStable(members, func(i, j int) bool {
		if members[i].Container.Running() != members[j].Container.Running() {
			return members[i].Container.Running()
		}
		if members[i].Name != members[j].Name {
			return members[i].Name < members[j].Name
		}
		return members[i].ID < members[j].ID
	})
}
