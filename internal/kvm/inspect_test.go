package kvm

import (
	"errors"
	"strings"
	"testing"
)

const domain = `<domain xmlns:qemu="urn:qemu"><name>test VM</name><uuid>` + id + `</uuid>
<memory unit="MiB">4096</memory><vcpu placement="static">4</vcpu>
<cpu mode="custom"><model>Haswell</model><topology sockets="1" cores="4" threads="1"/></cpu>
<metadata><qemu:description>private</qemu:description></metadata><!-- keep --></domain>`

func TestInspectAndSave(t *testing.T) {
	vm := VM{ID: id, Name: "test VM", State: "shut off", Source: Libvirt}
	c, err := Inspect(t.Context(), &fakeRunner{output: []string{domain}}, vm)
	if err != nil || c.Settings.MaxMemoryKiB != 4096*1024 {
		t.Fatal(err)
	}
	s := c.Settings
	s.Description = "中文\n<&> ' $(reboot)"
	s.Cores, s.VCPU, s.MaxVCPU = 8, 6, 8
	s.Model = "Broadwell"
	s.MemoryKiB, s.MaxMemoryKiB = 1024*1024, 8192*1024
	updated, err := patchXML(c, s)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeRunner{output: []string{"virsh", table, domain, strings.Replace(domain, "<!-- keep -->", "<!-- keep --><!-- secret -->", 1), domain, "", updated}}
	saved, err := Save(t.Context(), f, c, s)
	if err != nil || saved.Settings != s || !strings.Contains(f.input, "<!-- secret -->") || strings.Contains(saved.XML, "secret") || !strings.Contains(f.input, "<qemu:description>private</qemu:description></metadata><!-- keep -->") || strings.Contains(strings.Join(f.commands, " "), "reboot") {
		t.Fatalf("write %s err %v", f.input, err)
	}
	s.Description = ""
	if _, err := patchXML(saved, s); err != nil {
		t.Fatal(err)
	}
	if _, err := Save(t.Context(), &fakeRunner{output: []string{"virsh", table, updated}}, c, s); err != ErrChanged {
		t.Fatal(err)
	}
	if err := Power(t.Context(), &fakeRunner{output: []string{"virsh", table, domain, ""}}, c, Start); err != nil {
		t.Fatal(err)
	}
}

func TestProxmox(t *testing.T) {
	vm := VM{ID: "101", Name: "guest", State: "running", Source: Proxmox}
	raw := `{"digest":"1111111111222222222233333333334444444444","name":"guest","memory":"4096","cores":4}`
	c, err := parsePVE(vm, raw)
	if err != nil || c.Settings.MemoryKiB != 4096*1024 || c.Settings.VCPU != 4 {
		t.Fatal(err)
	}
	s := c.Settings
	s.Description = "备注"
	f := &fakeRunner{output: []string{"qm", "101 guest running", raw, "", strings.Replace(raw, "}", `,"description":"备注"}`, 1)}}
	if _, err := Save(t.Context(), f, c, s); err != nil || f.input != "备注" {
		t.Fatal(err)
	}
}

func TestRejectUnsafe(t *testing.T) {
	f := &fakeRunner{}
	for _, source := range []string{Libvirt, Proxmox} {
		if _, err := Inspect(t.Context(), f, VM{ID: "1; reboot", Name: "ok", Source: source}); err != ErrInvalid {
			t.Fatal(err)
		}
	}
	c, _ := parseXML(VM{ID: id, State: "shut off", Source: Libvirt}, domain)
	if c.ValidName("-foo") || c.ValidName("x; reboot") || Action("delete").Available("running") {
		t.Fatal("unsafe input")
	}
	if err := Power(t.Context(), f, c, ForceStop); err != ErrUnavailable {
		t.Fatal(err)
	}
}

func TestRenameAndPower(t *testing.T) {
	vm := VM{ID: id, Name: "test VM", State: "shut off", Source: Libvirt}
	c, err := parseXML(vm, domain)
	if err != nil {
		t.Fatal(err)
	}
	s := c.Settings
	s.Name = "new-name"
	renamed := strings.Replace(domain, "test VM", s.Name, 1)
	f := &fakeRunner{output: []string{"virsh", table, domain, "virsh", table, "", renamed, renamed}}
	if _, err := Save(t.Context(), f, c, s); err != nil || !strings.Contains(f.commands[5], "domrename "+id+" new-name") {
		t.Fatal(f.commands, err)
	}
	for _, tc := range []struct {
		state  string
		action Action
		verb   string
	}{
		{"running", Shutdown, "shutdown"}, {"running", ForceStop, "destroy"}, {"running", Pause, "suspend"}, {"paused", Resume, "resume"},
	} {
		c.State = tc.state
		f := &fakeRunner{output: []string{"virsh", strings.Replace(table, "shut off", tc.state, 1), domain, ""}}
		if err := Power(t.Context(), f, c, tc.action); err != nil || !strings.Contains(f.commands[3], tc.verb+" "+id) {
			t.Fatal(f.commands, err)
		}
	}
}

func TestRebootStopsThenStarts(t *testing.T) {
	tableRunning := strings.Replace(table, "shut off", "running", 1)
	c, err := parseXML(VM{ID: id, Name: "test VM", State: "running", Source: Libvirt}, domain)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeRunner{output: []string{"virsh", tableRunning, domain, "", "running", "shut off", ""}}
	if err := Power(t.Context(), f, c, Reboot); err != nil {
		t.Fatal(err)
	}
	if len(f.commands) != 7 ||
		!strings.Contains(f.commands[3], "shutdown "+id) ||
		!strings.Contains(f.commands[4], "domstate "+id) ||
		!strings.Contains(f.commands[5], "domstate "+id) ||
		!strings.Contains(f.commands[6], "start "+id) {
		t.Fatalf("reboot commands: %v", f.commands)
	}
	for _, command := range f.commands {
		if strings.Contains(command, "reboot ") {
			t.Fatalf("reboot still uses virsh reboot: %v", f.commands)
		}
	}
}

func TestRebootDoesNotStartWhenShutdownFails(t *testing.T) {
	tableRunning := strings.Replace(table, "shut off", "running", 1)
	c, err := parseXML(VM{ID: id, Name: "test VM", State: "running", Source: Libvirt}, domain)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeRunner{output: []string{"virsh", tableRunning, domain, "", "running"}, err: errors.New("exit 1")}
	if err := Power(t.Context(), f, c, Reboot); err == nil {
		t.Fatal("expected shutdown wait failure")
	}
	if len(f.commands) != 5 || !strings.Contains(f.commands[3], "shutdown "+id) || !strings.Contains(f.commands[4], "domstate "+id) {
		t.Fatalf("unexpected commands: %v", f.commands)
	}
	for _, command := range f.commands {
		if strings.Contains(command, "start "+id) {
			t.Fatalf("started after shutdown wait failed: %v", f.commands)
		}
	}
}

func TestProxmoxRebootStopsThenStarts(t *testing.T) {
	const raw = `{"digest":"1111111111222222222233333333334444444444","name":"guest","memory":"4096","cores":4}`
	vm := VM{ID: "101", Name: "guest", State: "running", Source: Proxmox}
	c, err := parsePVE(vm, raw)
	if err != nil {
		t.Fatal(err)
	}
	table := "VMID NAME STATUS MEM(MB) BOOTDISK(GB) PID\n101 guest running 4096 20 123"
	f := &fakeRunner{output: []string{"qm", table, raw, "", "status: running", "status: stopped", ""}}
	if err := Power(t.Context(), f, c, Reboot); err != nil {
		t.Fatal(err)
	}
	if len(f.commands) != 7 ||
		!strings.Contains(f.commands[3], "qm shutdown 101") ||
		!strings.Contains(f.commands[4], "qm status 101") ||
		!strings.Contains(f.commands[5], "qm status 101") ||
		!strings.Contains(f.commands[6], "qm start 101") {
		t.Fatalf("proxmox reboot commands: %v", f.commands)
	}
	for _, command := range f.commands {
		if strings.Contains(command, "qm reboot") {
			t.Fatalf("reboot still uses qm reboot: %v", f.commands)
		}
	}
}

func TestInspectNetworkDisk(t *testing.T) {
	raw := `<domain><name>net VM</name><uuid>` + id + `</uuid>
<memory unit="MiB">1024</memory><vcpu>2</vcpu><devices>
<interface type="bridge"><source bridge="br0"/><mac address="52:54:00:AA:BB:01"/></interface>
<interface type="network"><source network="default"/><mac address="52:54:00:aa:bb:02"/></interface>
<interface type="user"><mac address="52:54:00:aa:bb:03"/></interface>
<disk type="file" device="disk"><target dev="vda" bus="virtio"/></disk>
<disk type="file" device="cdrom"><target dev="sda" bus="sata"/></disk>
</devices></domain>`
	c, err := parseXML(VM{ID: id, State: "shut off", Source: Libvirt}, raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Networks) != 3 || c.Networks[0].Source != "br0" || c.Networks[0].mac != "52:54:00:aa:bb:01" ||
		c.Networks[1].Source != "default" || c.Networks[2].Source != "" {
		t.Fatalf("networks %+v", c.Networks)
	}
	if len(c.Disks) != 1 || c.Disks[0].Target != "vda" || c.Disks[0].Size != 0 {
		t.Fatalf("disks %+v", c.Disks)
	}
}

func TestProxmoxNetworkDisk(t *testing.T) {
	vm := VM{ID: "101", Name: "guest", State: "running", Source: Proxmox}
	raw := `{"digest":"1111111111222222222233333333334444444444","name":"guest","memory":"4096","cores":4,
"net0":"virtio=AA:BB:CC:DD:EE:01,bridge=vmbr0,firewall=1",
"net1":"e1000=11:22:33:44:55:66",
"scsi0":"local-lvm:vm-100-disk-0,size=32G",
"ide2":"local:iso/x.iso,media=cdrom",
"sata0":"local:vm-100-disk-1,size=1.5T",
"virtio1":"local:vm-100-disk-2,size=512M"}`
	c, err := parsePVE(vm, raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Networks) != 2 || c.Networks[0].Source != "vmbr0" || c.Networks[0].mac != "aa:bb:cc:dd:ee:01" ||
		c.Networks[1].Source != "" || c.Networks[1].mac != "11:22:33:44:55:66" {
		t.Fatalf("networks %+v", c.Networks)
	}
	if len(c.Disks) != 3 {
		t.Fatalf("disks %+v", c.Disks)
	}
	sizes := map[string]uint64{}
	for _, d := range c.Disks {
		sizes[d.Target] = d.Size
	}
	if sizes["scsi0"] != 32<<30 || sizes["sata0"] != 3<<39 || sizes["virtio1"] != 512<<20 {
		t.Fatalf("sizes %v", sizes)
	}
}

func TestParseDiskSizeRejects(t *testing.T) {
	for _, raw := range []string{"", "abc", "-1G", "0G", "12X", "1G2"} {
		if got := parseDiskSize(raw); got != 0 {
			t.Fatalf("parseDiskSize(%q) = %d", raw, got)
		}
	}
	if parseDiskSize("40G") != 40<<30 || parseDiskSize("512M") != 512<<20 || parseDiskSize("1024") != 1024 {
		t.Fatal("valid sizes rejected")
	}
}
