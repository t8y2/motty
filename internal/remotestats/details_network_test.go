package remotestats

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestParseDetailsReadsNetworkLinkAndSubnetData(t *testing.T) {
	data := []byte(
		"info\t4\t0.10\t0.20\t0.30\t100.0\tkernel\t4\n" +
			"netlink\teth0\tAA-BB-CC-DD-EE-FF\n" +
			"netaddr\teth0\t192.168.1.10\t24\n" +
			"netaddr\teth0\tfe80::1\t64\n" +
			"netaddr\teth0\t192.168.1.20\t255.255.255.0\n" +
			"netroute\teth0\t192.168.1.1\n" +
			"net\teth0\t10\t20\n" +
			"net\teth1\t3\t4\n" +
			"netaddr\teth1\t2001:db8::5\t64\n" +
			"netlink\teth1\tnot-a-mac\n" +
			"netroute\teth1\tnot-an-ip\n",
	)
	d, err := parseDetails(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Networks) != 2 {
		t.Fatalf("networks = %+v", d.Networks)
	}
	eth0 := d.Networks[0]
	if !reflect.DeepEqual(eth0.Addresses, []string{"192.168.1.10", "192.168.1.20", "fe80::1"}) {
		t.Fatalf("eth0 addresses = %q", eth0.Addresses)
	}
	if eth0.MAC != "aa:bb:cc:dd:ee:ff" {
		t.Fatalf("eth0 mac = %q", eth0.MAC)
	}
	if eth0.Gateway != "192.168.1.1" {
		t.Fatalf("eth0 gateway = %q", eth0.Gateway)
	}
	if eth0.Netmask != "255.255.255.0" {
		t.Fatalf("eth0 netmask = %q", eth0.Netmask)
	}
	eth1 := d.Networks[1]
	if eth1.MAC != "" || eth1.Gateway != "" || eth1.Netmask != "/64" {
		t.Fatalf("eth1 metadata = mac %q gateway %q netmask %q", eth1.MAC, eth1.Gateway, eth1.Netmask)
	}
}

func TestNormalizeNetworkMaskFormats(t *testing.T) {
	for _, test := range []struct {
		raw  string
		ipv6 bool
		want string
	}{
		{"24", false, "255.255.255.0"},
		{"/24", false, "255.255.255.0"},
		{"0xffffff00", false, "255.255.255.0"},
		{"255.255.0.0", false, "255.255.0.0"},
		{"0", false, "0.0.0.0"},
		{"32", false, "255.255.255.255"},
		{"33", false, ""},
		{"64", true, "/64"},
		{"prefixlen", true, ""},
		{"129", true, ""},
		{"", false, ""},
	} {
		if got := normalizeNetworkMask(test.raw, test.ipv6); got != test.want {
			t.Errorf("normalizeNetworkMask(%q, %v) = %q, want %q", test.raw, test.ipv6, got, test.want)
		}
	}
}

func TestNormalizeNetworkLinkFields(t *testing.T) {
	if got := normalizeNetworkMAC("AA-BB-CC-DD-EE-FF"); got != "aa:bb:cc:dd:ee:ff" {
		t.Fatalf("mac = %q", got)
	}
	for _, bad := range []string{"", "aa:bb:cc:dd:ee", "gg:bb:cc:dd:ee:ff", "aabbccddeeff"} {
		if got := normalizeNetworkMAC(bad); got != "" {
			t.Errorf("normalizeNetworkMAC(%q) = %q, want empty", bad, got)
		}
	}
	if got := normalizeNetworkGateway(" 192.168.1.1 "); got != "192.168.1.1" {
		t.Fatalf("gateway = %q", got)
	}
	if got := normalizeNetworkGateway("fe80::1%en0"); got != "fe80::1" {
		t.Fatalf("zoned IPv6 gateway = %q, want fe80::1", got)
	}
	if got := normalizeNetworkGateway("_gateway"); got != "" {
		t.Fatalf("named gateway = %q, want empty", got)
	}
}

func TestParseDetailsReadsZonedIPv6Gateway(t *testing.T) {
	data := []byte(
		"info\t4\t0.10\t0.20\t0.30\t100.0\tkernel\t4\n" +
			"net\teth0\t10\t20\n" +
			"netroute\teth0\tfe80::1%en0\n",
	)
	d, err := parseDetails(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Networks) != 1 || d.Networks[0].Gateway != "fe80::1" {
		t.Fatalf("zoned IPv6 gateway = %+v", d.Networks)
	}
}

func TestDetailsFallbackCollectsIPv6DefaultRoutes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell validation runs on Linux/macOS")
	}
	start := strings.Index(detailsCommand, "if command -v netstat")
	if start < 0 {
		t.Fatal("netstat fallback missing from details command")
	}
	end := strings.Index(detailsCommand[start:], "\nfi\n")
	if end <= 0 {
		t.Fatal("netstat fallback terminator missing")
	}
	script := detailsCommand[start : start+end+4]
	dir := t.TempDir()
	netstat := "#!/bin/sh\n" +
		"case \" $* \" in\n" +
		"*\" -6 \"*) printf '%s\\n' 'Kernel IPv6 routing table' 'Destination Next Hop Flag Met Ref Use If' '::/0 fe80::1%eth1 UGDAe 1024 0 0 eth1' '::/0 :: U 256 1 0 eth1' ;;\n" +
		"*) printf '%s\\n' 'Kernel IP routing table' 'Destination Gateway Genmask Flags Metric Ref Use Iface' '0.0.0.0 192.168.1.1 0.0.0.0 UG 100 0 0 eth0' ;;\n" +
		"esac\n"
	if err := os.WriteFile(filepath.Join(dir, "netstat"), []byte(netstat), 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", script)
	cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("netstat fallback failed: %v: %s", err, output)
	}
	data := append([]byte("info\t4\t0.10\t0.20\t0.30\t100.0\tkernel\t4\n"+
		"net\teth0\t10\t20\n"+
		"net\teth1\t11\t21\n"), output...)
	d, err := parseDetails(data)
	if err != nil {
		t.Fatal(err)
	}
	gateways := map[string]string{}
	for _, network := range d.Networks {
		gateways[network.Name] = network.Gateway
	}
	if gateways["eth0"] != "192.168.1.1" || gateways["eth1"] != "fe80::1" {
		t.Fatalf("fallback gateways = %v, output = %s", gateways, output)
	}
}
