package remotetools

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const containerNetworksFixture = `{"app_default":{"IPAddress":"172.18.0.2","Gateway":"172.18.0.1",` +
	`"MacAddress":"02:42:ac:12:00:02","Aliases":["shop-api","9a4f1b2c8e01"]},` +
	`"host":{"IPAddress":"","Gateway":"","MacAddress":"","Aliases":null}}`

func TestParseContainerNetworksReadsTheEndpoints(t *testing.T) {
	links, err := ParseContainerNetworks([]byte(containerNetworksFixture))
	if err != nil {
		t.Fatal(err)
	}
	if len(links) != 2 || links[0].Name != "app_default" || links[1].Name != "host" {
		t.Fatalf("links = %+v", links)
	}
	first := links[0]
	if first.IPAddress != "172.18.0.2" || first.Gateway != "172.18.0.1" ||
		first.MAC != "02:42:ac:12:00:02" || strings.Join(first.Aliases, ",") != "shop-api,9a4f1b2c8e01" {
		t.Fatalf("endpoint = %+v", first)
	}
}

func TestParseContainerNetworksRejectsSomethingElse(t *testing.T) {
	if _, err := ParseContainerNetworks([]byte("docker: 'inspect' requires an argument")); !errors.Is(err, ErrMalformed) {
		t.Fatalf("err = %v, want ErrMalformed", err)
	}
}

func TestParseNetworkOptionsSkipsLinesThatAreNotOptions(t *testing.T) {
	options, err := ParseNetworkOptions([]byte("bridge|bridge\nhost|host\nnot a row\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(options) != 2 || options[0] != (NetworkOption{Name: "bridge", Driver: "bridge"}) {
		t.Fatalf("options = %+v", options)
	}
}

func TestContainerJoinNetworkAsksForTheAddressItWasGiven(t *testing.T) {
	runner := &fixedRunner{}
	if err := ContainerJoinNetwork(context.Background(), runner, "app_default", "9a4f1b2c8e01", "172.18.0.9"); err != nil {
		t.Fatal(err)
	}
	if want := "docker network connect --ip 172.18.0.9 app_default 9a4f1b2c8e01 2>&1"; runner.asked != want {
		t.Fatalf("asked %q, want %q", runner.asked, want)
	}
	runner = &fixedRunner{}
	if err := ContainerJoinNetwork(context.Background(), runner, "app_default", "9a4f1b2c8e01", " "); err != nil {
		t.Fatal(err)
	}
	if want := "docker network connect app_default 9a4f1b2c8e01 2>&1"; runner.asked != want {
		t.Fatalf("asked %q, want %q", runner.asked, want)
	}
}

func TestContainerLeaveNetworkNamesTheNetwork(t *testing.T) {
	runner := &fixedRunner{}
	if err := ContainerLeaveNetwork(context.Background(), runner, "app_default", "9a4f1b2c8e01"); err != nil {
		t.Fatal(err)
	}
	if want := "docker network disconnect app_default 9a4f1b2c8e01 2>&1"; runner.asked != want {
		t.Fatalf("asked %q, want %q", runner.asked, want)
	}
}

func TestNetworkActionsRefuseArgumentsTheShellCouldRead(t *testing.T) {
	runner := &fixedRunner{}
	if err := ContainerJoinNetwork(context.Background(), runner, "app_default", "9a4f1b2c8e01", "1.2.3.4; rm -rf /"); err == nil {
		t.Fatal("a shell fragment was accepted as an address")
	}
	if err := ContainerJoinNetwork(context.Background(), runner, "app_default; rm -rf /", "9a4f1b2c8e01", ""); err == nil {
		t.Fatal("a shell fragment was accepted as a network")
	}
	if err := ContainerLeaveNetwork(context.Background(), runner, "app_default", "shop-api"); err == nil {
		t.Fatal("a container name was accepted as an id")
	}
	if runner.asked != "" {
		t.Fatalf("a refused action still ran %q", runner.asked)
	}
}

func TestValidStaticIPTakesIPv4Only(t *testing.T) {
	for _, value := range []string{"172.18.0.9", "10.0.0.1"} {
		if !ValidStaticIP(value) {
			t.Errorf("%q was refused", value)
		}
	}
	for _, value := range []string{"", "host", "fe80::1", "172.18.0.300"} {
		if ValidStaticIP(value) {
			t.Errorf("%q was accepted", value)
		}
	}
}

const networkAddressingFixture = `[{"Name":"app_default",` +
	`"IPAM":{"Config":[{"Subnet":"172.18.0.0/16","Gateway":"172.18.0.1"}]},` +
	`"Containers":{"9a4f1b2c8e01":{"Name":"shop-api","IPv4Address":"172.18.0.2/16"},` +
	`"bbbbbbbbbbbb":{"Name":"shop-web","IPv4Address":"172.18.0.3/16"}}}]`

func TestParseNetworkAddressingReadsSubnetGatewayAndUsers(t *testing.T) {
	addressing, err := ParseNetworkAddressing([]byte(networkAddressingFixture))
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := addressing["app_default"]
	if !ok {
		t.Fatalf("addressing = %+v", addressing)
	}
	if entry.Subnet != "172.18.0.0/16" || entry.Gateway != "172.18.0.1" {
		t.Fatalf("entry = %+v", entry)
	}
	if len(entry.Used) != 2 || entry.Used[0].Address != "172.18.0.2" || entry.Used[1].Name != "shop-web" {
		t.Fatalf("used = %+v", entry.Used)
	}
}

func TestCheckStaticAddressRefusesWhatTheNetworkCannotHold(t *testing.T) {
	addressing, err := ParseNetworkAddressing([]byte(networkAddressingFixture))
	if err != nil {
		t.Fatal(err)
	}
	entry := addressing["app_default"]
	if err := CheckStaticAddress(entry, "172.18.0.9", "9a4f1b2c8e01"); err != nil {
		t.Fatalf("a free address was refused: %v", err)
	}
	if err := CheckStaticAddress(entry, "172.18.0.3", "9a4f1b2c8e01"); !errors.Is(err, ErrAddressTaken) {
		t.Fatalf("a taken address: err = %v, want ErrAddressTaken", err)
	}
	var failure *Failure
	if err := CheckStaticAddress(entry, "172.18.0.3", "9a4f1b2c8e01"); !errors.As(err, &failure) || failure.Message != "shop-web" {
		t.Fatalf("the taken address does not name its holder: %v", err)
	}
	// The container may keep the address it already has.
	if err := CheckStaticAddress(entry, "172.18.0.2", "9a4f1b2c8e01"); err != nil {
		t.Fatalf("the container's own address was refused: %v", err)
	}
	if err := CheckStaticAddress(entry, "172.18.0.1", ""); !errors.Is(err, ErrAddressReserved) {
		t.Fatalf("the gateway: err = %v, want ErrAddressReserved", err)
	}
	if err := CheckStaticAddress(entry, "10.0.0.5", ""); !errors.Is(err, ErrAddressOutsideSubnet) {
		t.Fatalf("an address outside the subnet: err = %v", err)
	}
}
