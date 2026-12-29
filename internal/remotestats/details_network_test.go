package remotestats

import (
	"reflect"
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

func TestDetailsFallbackParsesIPv6DefaultRoutes(t *testing.T) {
	if !strings.Contains(detailsCommand, `$1 == "::/0"`) {
		t.Fatal("the non-iproute2 fallback must parse IPv6 default routes")
	}
}
