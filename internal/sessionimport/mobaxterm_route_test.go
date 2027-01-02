package sessionimport

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// mobaSSHLine is a session as MobaXterm writes it, with the numbered settings
// replaced.
func mobaSSHLine(name string, settings map[int]string) string {
	fields := strings.Split("0%10.0.0.5%22%deploy%%-1%-1%%%%%0%0%0%%%-1%0%0%0%%1080%%0%0%1%%0%%%%0%-1%-1%0", "%")
	for index, value := range settings {
		fields[index] = value
	}
	return name + "=#109#" + strings.Join(fields, "%") + "#MobaFont%10%0%0%-1%15%236,236,236#0# #-1\r\n"
}

func TestMobaXtermKeepsKeyGatewayAndProxy(t *testing.T) {
	dir := t.TempDir()
	key := []string{`C:\Users\me\.ssh\id.ppk`}
	for _, test := range []struct {
		name     string
		settings map[int]string
		want     *SSHSettings
		warnings int
	}{
		{"none", nil, nil, 0},
		{"key", map[int]string{14: `_CurrentDrive_:\Users\me\.ssh\id.ppk`}, &SSHSettings{IdentityFiles: key}, 0},
		{"key in another folder variable", map[int]string{14: `_ProfileDir_\.ssh\id.ppk`}, nil, 1},
		{"key file named like a folder variable", map[int]string{14: "_id_rsa"}, &SSHSettings{IdentityFiles: []string{"_id_rsa"}}, 0},
		{"key folder named like a folder variable", map[int]string{14: `_my_keys\id.ppk`}, &SSHSettings{IdentityFiles: []string{`_my_keys\id.ppk`}}, 0},
		{"gateway key in another folder variable", map[int]string{8: "bastion.example.com", 15: `_ProfileDir_\jump.ppk`},
			&SSHSettings{Jump: &SSHJump{Host: "bastion.example.com", Port: 22}}, 1},
		{"gateway", map[int]string{8: "bastion.example.com", 9: "2222", 10: "[jump]", 15: `_CurrentDrive_:\keys\jump.ppk`},
			&SSHSettings{Jump: &SSHJump{Host: "bastion.example.com", Port: 2222, User: "jump", KeyPath: `C:\keys\jump.ppk`}}, 0},
		{"gateway on the default port", map[int]string{8: "bastion.example.com", 10: "me__PERCENT__corp"},
			&SSHSettings{Jump: &SSHJump{Host: "bastion.example.com", Port: 22, User: "me%corp"}}, 0},
		{"socks5", map[int]string{19: "2", 20: "proxy.example.com", 21: "1081", 22: "me"},
			&SSHSettings{Proxy: &OutboundProxy{Kind: ProxySOCKS5, Address: "proxy.example.com:1081", User: "me"}}, 0},
		{"http", map[int]string{19: "3", 20: "::1", 21: "8080"},
			&SSHSettings{Proxy: &OutboundProxy{Kind: ProxyHTTPConnect, Address: "[::1]:8080"}}, 0},
		{"long proxy login", map[int]string{19: "2", 20: "proxy.example.com", 22: strings.Repeat("a", 256)},
			&SSHSettings{Proxy: &OutboundProxy{Kind: ProxySOCKS5, Address: "proxy.example.com:1080"}}, 1},
		{"everything", map[int]string{8: "bastion.example.com", 9: "22", 10: "jump", 14: `_CurrentDrive_:\Users\me\.ssh\id.ppk`, 19: "2", 20: "proxy.example.com"},
			&SSHSettings{
				IdentityFiles: key,
				Proxy:         &OutboundProxy{Kind: ProxySOCKS5, Address: "proxy.example.com:1080"},
				Jump:          &SSHJump{Host: "bastion.example.com", Port: 22, User: "jump"},
			}, 0},
	} {
		text := "[Bookmarks]\r\nSubRep=\r\nImgNum=42\r\n" + mobaSSHLine("db", test.settings)
		result, err := ParseMobaXterm(write(t, dir, "s.mxtsessions", []byte(text)))
		if err != nil || len(result.Entries) != 1 {
			t.Fatalf("%s: %+v %v", test.name, result, err)
		}
		if got := result.Entries[0]; got.Host != "10.0.0.5" || got.Port != 22 || got.User != "deploy" {
			t.Errorf("%s: entry = %+v", test.name, got)
		}
		if got := result.Entries[0].SSHSettings; !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s: settings = %+v, want %+v", test.name, got, test.want)
		}
		if len(result.Warnings) != test.warnings {
			t.Errorf("%s: warnings = %q, want %d", test.name, result.Warnings, test.warnings)
		}
	}
}

// A session whose gateway or proxy cannot be used must not become a host that
// connects directly, or through only a part of its route.
func TestMobaXtermSkipsSessionsWithAnUnusableRoute(t *testing.T) {
	gateway := map[int]string{8: "bastion.example.com", 9: "22"}
	for _, test := range []struct {
		name     string
		settings map[int]string
		reason   string
	}{
		{"gateway chain", map[int]string{8: "one.example.com__PIPE__two.example.com", 9: "22__PIPE__22", 10: "a__PIPE__b", 15: "__PIPE__"}, "more than one SSH gateway"},
		{"gateway with a bad port", map[int]string{8: "bastion.example.com", 9: "70000"}, "SSH gateway is not valid"},
		{"gateway with a bad host", map[int]string{8: "bad host"}, "SSH gateway is not valid"},
		{"socks4", map[int]string{19: "1", 20: "proxy.example.com"}, "kind of proxy"},
		{"telnet proxy", map[int]string{19: "4", 20: "proxy.example.com"}, "kind of proxy"},
		{"proxy command", map[int]string{19: "7", 21: "22", 26: "nc __PERCENT__host __PERCENT__port"}, "kind of proxy"},
		{"socks5 without an address", map[int]string{19: "2"}, "proxy is not valid"},
		{"http with a bad port", map[int]string{19: "3", 20: "proxy.example.com", 21: "0"}, "proxy is not valid"},
		{"good gateway with a socks4 proxy", map[int]string{8: gateway[8], 9: gateway[9], 19: "1", 20: "proxy.example.com"}, "kind of proxy"},
	} {
		// The sessions around it are still read.
		text := "[Bookmarks]\r\nSubRep=\r\nImgNum=42\r\n" + mobaSSHLine("before", nil) + mobaSSHLine("db", test.settings) + mobaSSHLine("after", gateway)
		result, err := ParseMobaXterm(write(t, t.TempDir(), "s.mxtsessions", []byte(text)))
		if err != nil || len(result.Entries) != 2 || result.Entries[0].Name != "before" || result.Entries[1].Name != "after" {
			t.Fatalf("%s: %+v %v", test.name, result, err)
		}
		if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "s.mxtsessions: db: skipped") || !strings.Contains(result.Warnings[0], test.reason) {
			t.Errorf("%s: warnings = %q, want one naming db and %q", test.name, result.Warnings, test.reason)
		}
	}
}

// An older MobaXterm writes fewer settings. The terminal settings after the
// next # must not be read in their place.
func TestMobaXtermShortSessionLineHasNoRoute(t *testing.T) {
	text := "[Bookmarks]\r\ndb=#109#0%10.0.0.5%22%deploy%%-1%-1%#MobaFont%10%0%0%-1%15%236,236,236%30,30,30%2%0%-1%2%x#0#\r\n"
	result, err := ParseMobaXterm(write(t, t.TempDir(), "s.mxtsessions", []byte(text)))
	if err != nil || len(result.Entries) != 1 {
		t.Fatalf("%+v %v", result, err)
	}
	if got := result.Entries[0].SSHSettings; got != nil || len(result.Warnings) != 0 {
		t.Fatalf("settings = %+v, warnings = %q, want none", got, result.Warnings)
	}
}

func TestMobaXtermExportKeepsOneGatewayAndSkipsAChain(t *testing.T) {
	result, err := ParseMobaXterm(filepath.Join("testdata", "mobaxterm_routes.mxtsessions"))
	if err != nil || len(result.Entries) != 2 {
		t.Fatalf("%+v %v", result, err)
	}
	direct, routed := result.Entries[0], result.Entries[1]
	if direct.Name != "direct" || direct.SSHSettings != nil {
		t.Errorf("direct = %+v", direct)
	}
	want := &SSHSettings{Jump: &SSHJump{Host: "bastion.example.com", Port: 2222, User: "jump"}}
	if routed.Name != "one gateway" || routed.Group != "Servers" || !reflect.DeepEqual(routed.SSHSettings, want) {
		t.Errorf("routed = %+v, settings = %+v", routed, routed.SSHSettings)
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "gateway chain: skipped") {
		t.Errorf("warnings = %q", result.Warnings)
	}
}
