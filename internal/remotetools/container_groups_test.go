package remotetools

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

const (
	appNetworkID  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	hostNetworkID = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func networkListing() string {
	return "aaaaaaaaaaaa|app_default|bridge|local\n" +
		"bbbbbbbbbbbb|host|host|local\n"
}

func networkInspectWithMembers() string {
	return `[{"Name":"app_default","Id":"` + appNetworkID + `",` +
		`"IPAM":{"Config":[{"Subnet":"172.18.0.0/16"}]},` +
		`"Containers":{` +
		`"9a4f1b2c8e01` + strings.Repeat("0", 52) + `":{"Name":"shop-api","IPv4Address":"172.18.0.2/16","MacAddress":"02:42:ac:12:00:02"},` +
		`"3c8e7a1f4b02` + strings.Repeat("0", 52) + `":{"Name":"shop-postgres","IPv4Address":"172.18.0.3/16","IPv6Address":"fd00::3/64","MacAddress":"02:42:ac:12:00:03"}}},` +
		`{"Name":"host","Id":"` + hostNetworkID + `","IPAM":{"Config":null},"Containers":{}}]`
}

func TestReadNetworksAttachesMembersFromTheSameInspect(t *testing.T) {
	runner := &scriptedRunner{results: []scriptedResult{
		{output: networkListing()},
		{output: networkInspectWithMembers()},
	}}
	inventory, err := ReadNetworks(context.Background(), runner)
	if err != nil || len(inventory.Networks) != 2 {
		t.Fatalf("inventory = %+v, %v", inventory, err)
	}
	if len(runner.commands) != 2 || runner.commands[1] != "docker network inspect aaaaaaaaaaaa bbbbbbbbbbbb" {
		t.Fatalf("commands = %q", runner.commands)
	}
	if inventory.Networks[0].Cells[networkSubnetCell] != "172.18.0.0/16" {
		t.Fatalf("subnet = %+v", inventory.Networks[0])
	}
	members := inventory.Endpoints["aaaaaaaaaaaa"]
	if len(members) != 2 {
		t.Fatalf("members = %+v", members)
	}
	// The map the engine prints has no order; name order makes the rows stable.
	if members[0].Name != "shop-api" || members[1].Name != "shop-postgres" {
		t.Fatalf("members are not sorted by name: %+v", members)
	}
	if members[0].IPv4 != "172.18.0.2" || members[0].MAC != "02:42:ac:12:00:02" {
		t.Fatalf("endpoint lost its address: %+v", members[0])
	}
	if members[1].IPv6 != "fd00::3" {
		t.Fatalf("IPv6 kept the prefix length: %+v", members[1])
	}
	if members[0].Listed || members[0].Container.ID != "" {
		t.Fatalf("a member is listed before the container table joins: %+v", members[0])
	}
	if len(inventory.Endpoints["bbbbbbbbbbbb"]) != 0 {
		t.Fatalf("host network has members: %+v", inventory.Endpoints["bbbbbbbbbbbb"])
	}
}

func TestReadNetworksToleratesAnInspectWithoutContainers(t *testing.T) {
	// Some engines answer without the field, and an unreadable answer must not
	// take the tab down: the listing and its subnets still stand.
	for name, output := range map[string]string{
		"missing": `[{"Name":"app_default","Id":"` + appNetworkID + `","IPAM":{"Config":[{"Subnet":"172.18.0.0/16"}]}}]`,
		"null":    `[{"Name":"app_default","Id":"` + appNetworkID + `","Containers":null}]`,
		"garbage": `not json`,
	} {
		t.Run(name, func(t *testing.T) {
			runner := &scriptedRunner{results: []scriptedResult{
				{output: networkListing()},
				{output: output},
			}}
			inventory, err := ReadNetworks(context.Background(), runner)
			if err != nil || len(inventory.Networks) != 2 {
				t.Fatalf("inventory = %+v, %v", inventory, err)
			}
			if len(inventory.Endpoints) != 0 {
				t.Fatalf("members came from %q: %+v", output, inventory.Endpoints)
			}
		})
	}
}

func TestReadNetworksReadsPodmanInterfaceAddresses(t *testing.T) {
	podman := `[{"name":"podman","id":"` + appNetworkID + `","subnets":[{"subnet":"10.88.0.0/16"}],` +
		`"containers":{"9a4f1b2c8e01` + strings.Repeat("0", 52) + `":{"name":"web",` +
		`"interfaces":{"eth0":{"subnets":[{"ipnet":"10.88.0.2/16"},{"ipnet":"fd00::2/64"}]}}}}}]`
	runner := &scriptedRunner{results: []scriptedResult{
		{output: "aaaaaaaaaaaa|app_default|bridge|local\n"},
		{output: podman},
	}}
	inventory, err := ReadNetworks(context.Background(), runner)
	if err != nil {
		t.Fatal(err)
	}
	members := inventory.Endpoints["aaaaaaaaaaaa"]
	if len(members) != 1 || members[0].IPv4 != "10.88.0.2" || members[0].IPv6 != "fd00::2" {
		t.Fatalf("Podman endpoints = %+v", members)
	}
}

func TestBuildNetworkGroupsJoinsTheContainerTable(t *testing.T) {
	networks, err := ParseResources(Networks, []byte(networkListing()), 4)
	if err != nil {
		t.Fatal(err)
	}
	endpoints := map[string][]Member{
		"aaaaaaaaaaaa": {
			{ID: "9a4f1b2c8e01" + strings.Repeat("0", 52), Name: "shop-api", IPv4: "172.18.0.2"},
			{ID: "ffffffffffff" + strings.Repeat("0", 52), Name: "gone"},
			{ID: "3c8e7a1f4b02" + strings.Repeat("0", 52), Name: "shop-worker"},
		},
	}
	containers := []Container{
		{ID: "9a4f1b2c8e01", Name: "shop-api", Image: "shop/api:v2", State: "running", Status: "Up 2 hours", Ports: "0.0.0.0:8080->8080/tcp"},
		{ID: "3c8e7a1f4b02", Name: "shop-worker", Image: "shop/worker:v2", State: "exited", Status: "Exited (0) 1 hour ago"},
	}
	groups := BuildNetworkGroups(NetworkInventory{Networks: networks, Endpoints: endpoints}, containers)
	if len(groups) != 2 || len(groups[0].Members) != 3 {
		t.Fatalf("groups = %+v", groups)
	}
	members := groups[0].Members
	// Running containers come first, then names, so a refresh paints in order.
	if members[0].Name != "shop-api" || !members[0].Listed || members[0].Container.Image != "shop/api:v2" {
		t.Fatalf("first member = %+v", members[0])
	}
	if members[1].Name != "gone" || members[1].Listed || members[1].Container.Image != "" {
		t.Fatalf("a container the listing never had must stay unlisted: %+v", members[1])
	}
	if members[2].Name != "shop-worker" || !members[2].Listed || members[2].Container.State != "exited" {
		t.Fatalf("a stopped member = %+v", members[2])
	}
}

func TestBuildImageGroupsMatchesContainersByReference(t *testing.T) {
	images, err := ParseResources(Images, []byte(
		"sha256:1111111111111111|nginx:latest|62 MB|2 weeks|2\n"+
			"sha256:2222222222222222|shop/api:v2|180 MB|3 days|1\n"+
			"sha256:3333333333333333|<none>:<none>|10 MB|1 hour|0\n"), 5)
	if err != nil {
		t.Fatal(err)
	}
	containers := []Container{
		{ID: "aaa1", Name: "web", Image: "nginx", State: "running"},
		{ID: "bbb2", Name: "api", Image: "shop/api:v2", State: "running"},
		{ID: "ccc3", Name: "old", Image: "sha256:333333333333", State: "exited"},
	}
	groups := BuildImageGroups(images, containers)
	if len(groups) != 3 {
		t.Fatalf("groups = %+v", groups)
	}
	// A container started from "nginx" names the same image as "nginx:latest".
	if len(groups[0].Members) != 1 || groups[0].Members[0].Container.Name != "web" {
		t.Fatalf("nginx members = %+v", groups[0].Members)
	}
	if len(groups[1].Members) != 1 || groups[1].Members[0].Container.Name != "api" {
		t.Fatalf("api members = %+v", groups[1].Members)
	}
	// An untagged image is matched by the ID its containers still reference.
	if len(groups[2].Members) != 1 || groups[2].Members[0].Container.Name != "old" {
		t.Fatalf("dangling members = %+v", groups[2].Members)
	}
}

func TestReadNetworksSkipsTheInspectWhenThereAreNone(t *testing.T) {
	runner := &scriptedRunner{results: []scriptedResult{{output: ""}}}
	inventory, err := ReadNetworks(context.Background(), runner)
	if err != nil || len(inventory.Networks) != 0 || len(runner.commands) != 1 {
		t.Fatalf("inventory = %+v, commands = %q, %v", inventory, runner.commands, err)
	}
}

func TestBuildImageGroupsKeepsDigestPinnedImagesApart(t *testing.T) {
	const firstDigest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	const secondDigest = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	images, err := ParseResources(Images, []byte(
		"sha256:aaaaaaaaaaaaaaaa|repo@"+firstDigest+"|10 MB|1 hour|0\n"+
			"sha256:bbbbbbbbbbbbbbbb|repo@"+secondDigest+"|10 MB|1 hour|0\n"+
			"sha256:cccccccccccccccc|repo:latest|10 MB|1 hour|0\n"), 5)
	if err != nil {
		t.Fatal(err)
	}
	containers := []Container{
		{ID: "aaa1", Name: "first", Image: "repo@" + firstDigest, State: "running"},
		{ID: "bbb2", Name: "second", Image: "repo@" + secondDigest, State: "running"},
		{ID: "ccc3", Name: "latest", Image: "repo", State: "running"},
	}
	groups := BuildImageGroups(images, containers)
	if len(groups) != 3 {
		t.Fatalf("groups = %+v", groups)
	}
	if len(groups[0].Members) != 1 || groups[0].Members[0].Container.Name != "first" {
		t.Fatalf("first digest members = %+v", groups[0].Members)
	}
	if len(groups[1].Members) != 1 || groups[1].Members[0].Container.Name != "second" {
		t.Fatalf("second digest members = %+v", groups[1].Members)
	}
	if len(groups[2].Members) != 1 || groups[2].Members[0].Container.Name != "latest" {
		t.Fatalf("tagged image members = %+v", groups[2].Members)
	}
}

// A network with more containers than one resource shows keeps every running
// container before truncating members, even when its name sorts last.
func TestNetworkGroupsKeepRunningMembersBeforeTruncating(t *testing.T) {
	report := networkInspectReport{ID: appNetworkID, Name: "app_default", Containers: map[string]networkEndpoint{}}
	containers := make([]Container, 0, maxGroupMembers+1)
	for i := 0; i < maxGroupMembers; i++ {
		id := fmt.Sprintf("%012d", i)
		name := fmt.Sprintf("a%03d", i)
		report.Containers[id] = networkEndpoint{Name: name}
		containers = append(containers, Container{ID: id, Name: name, State: "exited"})
	}
	const runningID = "999999999999"
	report.Containers[runningID] = networkEndpoint{Name: "zzz-running"}
	containers = append(containers, Container{ID: runningID, Name: "zzz-running", State: "running"})

	members := networkMembersOf(report)
	if len(members) != maxGroupMembers+1 {
		t.Fatalf("networkMembersOf kept %d members before the container join, want %d", len(members), maxGroupMembers+1)
	}
	networks, err := ParseResources(Networks, []byte(networkListing()), 4)
	if err != nil {
		t.Fatal(err)
	}
	groups := BuildNetworkGroups(NetworkInventory{
		Networks:  networks,
		Endpoints: map[string][]Member{"aaaaaaaaaaaa": members},
	}, containers)
	if len(groups) != 2 || len(groups[0].Members) != maxGroupMembers {
		t.Fatalf("truncated groups = %d members %d", len(groups), len(groups[0].Members))
	}
	if groups[0].Members[0].Name != "zzz-running" {
		t.Fatalf("the running container was dropped by truncation: first = %+v", groups[0].Members[0])
	}
}
