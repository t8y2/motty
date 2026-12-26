package kvm

import (
	"context"
	"slices"
	"strings"
	"testing"
)

type runtimeRunner struct {
	outputs  []string
	errs     []error
	commands []string
}

func (r *runtimeRunner) RunCommand(_ context.Context, command string, _ int) ([]byte, error) {
	index := len(r.commands)
	r.commands = append(r.commands, command)
	output := ""
	if index < len(r.outputs) {
		output = r.outputs[index]
	}
	var err error
	if index < len(r.errs) {
		err = r.errs[index]
	}
	return []byte(output), err
}

func TestRuntimeLibvirt(t *testing.T) {
	config := Config{
		VM:       VM{ID: id, Name: "guest", State: "running", Source: Libvirt},
		Networks: []Network{{Source: "br0", mac: "52:54:00:aa:bb:01"}, {Source: "default", mac: "52:54:00:aa:bb:02"}},
		Disks:    []Disk{{Target: "vda"}, {Target: "vdb"}},
	}
	addresses := ` Name       MAC address          Protocol     Address
-------------------------------------------------------------------------------
 vnet0      52:54:00:AA:BB:01    ipv4         192.168.1.20/24
 vnet0      52:54:00:AA:BB:01    ipv6         fe80::1/64
 vnet1      52:54:00:aa:bb:02    ipv4         10.0.0.5/16
 eth0       52:54:00:cc:cc:cc    ipv4         192.168.9.9/24
`
	runner := &runtimeRunner{outputs: []string{
		addresses,
		"Capacity:       42949672960\nAllocation:     12582912\nPhysical:       12582912\n",
		"Capacity:       107374182400\nAllocation:     107374182400\nPhysical:       107374182400\n",
	}}
	got := Runtime(t.Context(), runner, config)
	if !slices.Equal(got.Networks[0].IPs, []string{"192.168.1.20"}) || !slices.Equal(got.Networks[1].IPs, []string{"10.0.0.5"}) {
		t.Fatalf("networks %+v", got.Networks)
	}
	if got.Disks[0].Size != 40<<30 || got.Disks[1].Size != 100<<30 {
		t.Fatalf("disks %+v", got.Disks)
	}
	if len(runner.commands) != 3 || !strings.Contains(runner.commands[0], "domifaddr "+id) ||
		!strings.Contains(runner.commands[1], "domblkinfo "+id+" vda") ||
		!strings.Contains(runner.commands[2], "domblkinfo "+id+" vdb") {
		t.Fatalf("commands %v", runner.commands)
	}
}

func TestRuntimeStoppedNoCommands(t *testing.T) {
	runner := &runtimeRunner{}
	config := Config{
		VM:       VM{ID: id, State: "shut off", Source: Libvirt},
		Networks: []Network{{Source: "br0", mac: "52:54:00:aa:bb:01"}},
		Disks:    []Disk{{Target: "vda"}},
	}
	got := Runtime(t.Context(), runner, config)
	if len(runner.commands) != 0 || len(got.Networks[0].IPs) != 0 || got.Disks[0].Size != 0 {
		t.Fatalf("commands %v config %+v", runner.commands, got)
	}
}

func TestRuntimePartialFailure(t *testing.T) {
	runner := &runtimeRunner{
		outputs: []string{
			"error: Failed to get interface addresses", "",
			"", "", "Permission denied", "Capacity:       10737418240\n",
		},
		errs: []error{exitError(1), nil, nil, nil, exitError(1), nil},
	}
	config := Config{
		VM:       VM{ID: id, State: "running", Source: Libvirt},
		Networks: []Network{{Source: "br0", mac: "52:54:00:aa:bb:01"}},
		Disks:    []Disk{{Target: "vda"}},
	}
	got := Runtime(t.Context(), runner, config)
	if len(got.Networks[0].IPs) != 0 || got.Disks[0].Size != 10<<30 {
		t.Fatalf("config %+v", got)
	}
}

func TestRuntimeLibvirtAddressSources(t *testing.T) {
	empty := " Name       MAC address          Protocol     Address\n-------------------------------------------------------------------------------\n"
	addresses := empty + " vnet0      52:54:00:AA:BB:01    ipv4         192.168.1.20/24\n"
	runner := &runtimeRunner{
		outputs: []string{empty, "error: guest agent is not running", empty, addresses},
		errs:    []error{nil, exitError(1), nil, nil},
	}
	config := Config{
		VM:       VM{ID: id, State: "running", Source: Libvirt},
		Networks: []Network{{Source: "br0", mac: "52:54:00:aa:bb:01"}},
	}
	got := Runtime(t.Context(), runner, config)
	if !slices.Equal(got.Networks[0].IPs, []string{"192.168.1.20"}) {
		t.Fatalf("networks %+v", got.Networks)
	}
	if len(runner.commands) != 4 || !strings.Contains(runner.commands[1], "--source agent") ||
		!strings.Contains(runner.commands[2], "--source lease") ||
		!strings.Contains(runner.commands[3], "--source arp") {
		t.Fatalf("commands %v", runner.commands)
	}
}

func TestRuntimeBridgeNeighbors(t *testing.T) {
	const neighbors = `192.168.31.68 dev br0 FAILED
192.168.31.100 dev br0 lladdr d8:5e:d3:6f:37:d7 STALE
192.168.31.192 dev br1 lladdr 52:54:00:65:45:9b REACHABLE
192.168.31.193 dev br0 lladdr 52:54:00:65:45:9b FAILED
192.168.31.194 dev br0 lladdr 52:54:00:65:45:9b INCOMPLETE
fe80::1 dev br0 lladdr 52:54:00:65:45:9b STALE
invalid dev br0 lladdr 52:54:00:65:45:9b STALE
192.168.31.191 dev br0 lladdr 52:54:00:65:45:9b STALE
192.168.31.191 dev br0 lladdr 52:54:00:65:45:9B REACHABLE
192.168.31.197 dev br0 lladdr 52:54:00:d9:64:f4 REACHABLE`
	runner := &runtimeRunner{
		outputs: []string{"", "QEMU guest agent is not connected", "", "", neighbors},
		errs:    []error{nil, exitError(1)},
	}
	config := Config{
		VM:       VM{ID: id, State: "running", Source: Libvirt},
		Networks: []Network{{Source: "br0", mac: "52:54:00:65:45:9b"}, {Source: "br0", mac: "52:54:00:d9:64:f4"}},
	}
	got := Runtime(t.Context(), runner, config)
	if !slices.Equal(got.Networks[0].IPs, []string{"192.168.31.191"}) || !slices.Equal(got.Networks[1].IPs, []string{"192.168.31.197"}) {
		t.Fatalf("networks %+v", got.Networks)
	}
	if len(runner.commands) != 5 || !strings.Contains(runner.commands[4], "ip -4 neigh show") {
		t.Fatalf("commands %v", runner.commands)
	}
}

func TestRuntimeDoesNotTreatLibvirtNetworkNameAsBridge(t *testing.T) {
	vm := VM{ID: id, State: "running", Source: Libvirt}
	config, err := parseXML(vm, `<domain><name>guest</name><uuid>`+id+`</uuid><memory>1024</memory><vcpu>1</vcpu>
<devices><interface type='network'><source network='br0'/><mac address='52:54:00:65:45:9b'/></interface></devices></domain>`)
	if err != nil {
		t.Fatal(err)
	}
	runner := &runtimeRunner{outputs: []string{"", "", "", "", "192.168.31.191 dev br0 lladdr 52:54:00:65:45:9b STALE"}}
	got := Runtime(t.Context(), runner, config)
	if len(got.Networks[0].IPs) != 0 || len(runner.commands) != 4 {
		t.Fatalf("networks %+v, commands %v", got.Networks, runner.commands)
	}
}

func TestRuntimeBridgeARPOnlyFillsMissingIPs(t *testing.T) {
	const arp = `IP address       HW type     Flags       HW address            Mask     Device
192.168.31.199   0x1         0x2         52:54:00:d9:64:f4     *        br0
192.168.31.190   0x1         0x0         52:54:00:65:45:9b     *        br0
192.168.31.191   0x1         0x2         52:54:00:65:45:9b     *        br0`
	runner := &runtimeRunner{outputs: []string{"vnet1 52:54:00:d9:64:f4 ipv4 192.168.31.197/24", arp}}
	config := Config{
		VM:       VM{ID: id, State: "running", Source: Libvirt},
		Networks: []Network{{Source: "br0", mac: "52:54:00:65:45:9b"}, {Source: "br0", mac: "52:54:00:d9:64:f4"}},
	}
	got := Runtime(t.Context(), runner, config)
	if !slices.Equal(got.Networks[0].IPs, []string{"192.168.31.191"}) || !slices.Equal(got.Networks[1].IPs, []string{"192.168.31.197"}) {
		t.Fatalf("networks %+v", got.Networks)
	}
	if len(runner.commands) != 2 || !strings.Contains(runner.commands[1], "/proc/net/arp") {
		t.Fatalf("commands %v", runner.commands)
	}
}

func TestRuntimeProxmox(t *testing.T) {
	agent := ` [{"name":"lo","hardware-address":"00:00:00:00:00:00","ip-addresses":[{"ip-address":"127.0.0.1","ip-address-type":"ipv4","prefix":8}]},
{"name":"eth0","hardware-address":"AA:BB:CC:DD:EE:01","ip-addresses":[{"ip-address":"192.168.50.10","ip-address-type":"ipv4","prefix":24},{"ip-address":"fe80::1","ip-address-type":"ipv6","prefix":64}]},
{"name":"ens3","hardware-address":"aa:bb:cc:dd:ee:02","ip-addresses":[{"ip-address":"10.1.2.3","ip-address-type":"ipv4","prefix":24}]}]`
	for _, raw := range []string{agent, `{"result":` + agent + `}`} {
		runner := &runtimeRunner{outputs: []string{raw}}
		config := Config{
			VM:       VM{ID: "101", State: "running", Source: Proxmox},
			Networks: []Network{{Source: "vmbr0", mac: "aa:bb:cc:dd:ee:01"}, {Source: "vmbr0", mac: "aa:bb:cc:dd:ee:02"}},
			Disks:    []Disk{{Target: "scsi0", Size: 32 << 30}},
		}
		got := Runtime(t.Context(), runner, config)
		if !slices.Equal(got.Networks[0].IPs, []string{"192.168.50.10"}) || !slices.Equal(got.Networks[1].IPs, []string{"10.1.2.3"}) {
			t.Fatalf("networks %+v", got.Networks)
		}
		if len(runner.commands) != 1 || !strings.Contains(runner.commands[0], "qm agent 101 network-get-interfaces") {
			t.Fatalf("commands %v", runner.commands)
		}
	}
	runner := &runtimeRunner{outputs: []string{"error: guest agent is not running"}, errs: []error{exitError(1)}}
	config := Config{
		VM:       VM{ID: "101", State: "running", Source: Proxmox},
		Networks: []Network{{Source: "vmbr0", mac: "aa:bb:cc:dd:ee:01"}},
		Disks:    []Disk{{Target: "scsi0", Size: 32 << 30}},
	}
	got := Runtime(t.Context(), runner, config)
	if len(got.Networks[0].IPs) != 0 || got.Disks[0].Size != 32<<30 {
		t.Fatalf("config %+v", got)
	}
}
