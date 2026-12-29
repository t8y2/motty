package workbench

import (
	"net"
	"slices"
	"testing"
	"time"
)

func TestHostWakeFieldsSaveAndReload(t *testing.T) {
	_, opts := newWorld(t)
	state := newTestState(t, opts)
	host := addStreamHost(state, Host{ID: 1, CatalogID: "nas-1", Label: "NAS", Address: "nas.example.com", User: "ops", Port: 22, Protocol: protocolSSH})
	state.save()

	state.openEditHostID(host.ID)
	state.editor.wakeMAC.Insert("001A2B3C4D5")
	state.Click(hitDialogSubmit)
	if state.dialogError != state.messages.ErrHostWake || !state.editor.detailsOpen {
		t.Fatalf("a short MAC address gave %q", state.dialogError)
	}
	state.editor.wakeMAC.Insert("E")
	state.editor.wakeTarget.Insert(" 192.168.1.255:7 ")
	state.Click(hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatalf("edit failed: %q", state.dialogError)
	}
	state.save()

	reloaded := newTestState(t, opts)
	i := slices.IndexFunc(reloaded.hosts, func(h Host) bool { return h.Label == "NAS" })
	if i < 0 {
		t.Fatal("the host was not saved")
	}
	got := reloaded.hosts[i]
	if got.WakeMAC != "00:1a:2b:3c:4d:5e" || got.WakeTarget != "192.168.1.255:7" {
		t.Fatalf("reloaded host wakes %q at %q", got.WakeMAC, got.WakeTarget)
	}
	imported, ok := reloaded.hostFromCatalogEntry(savedHostFromHost(got))
	if !ok || imported.WakeMAC != got.WakeMAC || imported.WakeTarget != got.WakeTarget {
		t.Fatalf("an exported host came back waking %q at %q", imported.WakeMAC, imported.WakeTarget)
	}
	reloaded.openEditHostID(got.ID)
	if reloaded.editor.wakeMAC.String() != got.WakeMAC || !reloaded.editor.detailsOpen {
		t.Fatal("editing the host does not show its MAC address")
	}
}

func TestHostMenuWakesOnlyHostsWithAMACAddress(t *testing.T) {
	listener, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	posted := make(chan func(), 1)
	opts := testOptions(t)
	opts.Post = func(run func()) { posted <- run }
	state := newTestState(t, opts)
	state.hosts = []Host{
		{ID: 1, Label: "NAS", Address: "nas", Protocol: protocolSSH, WakeMAC: "00:1a:2b:3c:4d:5e", WakeTarget: listener.LocalAddr().String()},
		{ID: 2, Label: "Router", Address: "router", Protocol: protocolSSH},
		{ID: 3, Label: "Phone", Address: "phone", Protocol: protocolADB, WakeMAC: "00:1a:2b:3c:4d:5f"},
	}
	for _, host := range state.hosts[1:] {
		if hosts := state.hostMenuWakeHosts(host); len(hosts) != 0 {
			t.Fatalf("%s offers Wake Up", host.Label)
		}
	}
	state.hostSelections = []uint32{1, 2, 3}
	state.hostMenu = hostMenu{host: 2, checked: true}
	state.chooseHostMenu(hitHostMenuWake)

	_ = listener.SetReadDeadline(time.Now().Add(5 * time.Second))
	buffer := make([]byte, 200)
	if n, _, err := listener.ReadFrom(buffer); err != nil || n != 102 || buffer[6] != 0x00 || buffer[11] != 0x5e {
		t.Fatalf("received %d bytes, %v", n, err)
	}
	select {
	case run := <-posted:
		run()
	case <-time.After(5 * time.Second):
		t.Fatal("no result was reported")
	}
	if state.status != "NAS" {
		t.Fatalf("status = %q", state.status)
	}
}

func TestHostsPanelMenuWakesTheSelectedHosts(t *testing.T) {
	listener, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	state := newTestState(t, testOptions(t))
	first := addStreamHost(state, Host{ID: 1, Label: "NAS", Address: "nas", Protocol: protocolSSH, WakeMAC: "00:1a:2b:3c:4d:5e", WakeTarget: listener.LocalAddr().String()})
	second := addStreamHost(state, Host{ID: 2, Label: "Router", Address: "router", Protocol: protocolSSH})
	state.hostsPanel.batch.ids = []uint32{second.ID}
	if len(state.wakeableHosts(state.hostsPanel.batch.ids)) != 0 {
		t.Fatal("a host without a MAC address can be woken")
	}
	state.hostsPanel.batch.ids = []uint32{second.ID, first.ID}
	state.hostsPanel.batch.includesHidden = true
	state.chooseHostsPanelAction(hitHostMenuWake)

	_ = listener.SetReadDeadline(time.Now().Add(5 * time.Second))
	buffer := make([]byte, 200)
	if n, _, err := listener.ReadFrom(buffer); err != nil || n != 102 {
		t.Fatalf("received %d bytes, %v", n, err)
	}
}

func TestHostWakeFieldsInTheExcelSheet(t *testing.T) {
	state := newTestState(t, testOptions(t))
	host := Host{ID: 1, Label: "NAS", Address: "nas", Protocol: protocolSSH, WakeMAC: "00:1a:2b:3c:4d:5e", WakeTarget: "192.168.1.255:7"}
	data, _, err := state.buildHostCatalogWorkbook([]Host{host, {ID: 2, Label: "Router", Address: "router", Protocol: protocolSSH}}, false)
	if err != nil {
		t.Fatal(err)
	}
	imported, err := state.readHostCatalogWorkbook(data)
	if err != nil || len(imported.document.Hosts) != 2 {
		t.Fatalf("read %d hosts, %v, %v", len(imported.document.Hosts), imported.problems, err)
	}
	if got := imported.document.Hosts[0]; got.WakeMAC != host.WakeMAC || got.WakeTarget != host.WakeTarget {
		t.Fatalf("the sheet came back waking %q at %q", got.WakeMAC, got.WakeTarget)
	}
	if got := imported.document.Hosts[1]; got.WakeMAC != "" || got.WakeTarget != "" {
		t.Fatalf("the router came back waking %q at %q", got.WakeMAC, got.WakeTarget)
	}
}
