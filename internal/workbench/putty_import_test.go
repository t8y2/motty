package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"motty/internal/sessionimport"
	"motty/internal/sshconn"
)

// A PuTTY session that skips its proxy connects directly, and does not take
// Motty's global proxy instead.
func TestSessionImportKeepsPuTTYProxyRoute(t *testing.T) {
	const proxy = "ProxyMethod=2\nProxyHost=own.example\nProxyPort=1080\n"
	for _, test := range []struct {
		name, session string
		want          string // the proxy the connection uses, "" for none
	}{
		{"no proxy", "HostName=db.example\nProxyMethod=0\n", "global.example:1080"},
		{"loopback", "HostName=127.0.0.1\nPortNumber=2222\n" + proxy, ""},
		{"opted-in loopback", "HostName=127.0.0.1\nPortNumber=2222\nProxyLocalhost=1\n" + proxy, "own.example:1080"},
		{"loopback with a proxy Motty lacks", "HostName=127.0.0.1\nProxyMethod=5\n", ""},
		{"excluded", "HostName=db.example\nProxyExcludeList=*.example\n" + proxy, ""},
		{"excluded by a rule Motty lacks", "HostName=db.example\nProxyExcludeList=db*\n" + proxy, ""},
		{"literal leading dot", "HostName=db.example\nProxyExcludeList=.example\n" + proxy, "own.example:1080"},
		{"long proxy username", "HostName=db.example\nProxyUsername=" + strings.Repeat("a", 256) + "\n" + proxy, "own.example:1080"},
		{"not excluded", "HostName=db.example\nProxyExcludeList=10.*,*.test\n" + proxy, "own.example:1080"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, options := newWorld(t)
			state := newTestState(t, options)
			t.Cleanup(state.Close)
			state.proxy = outboundProxy{kind: sshconn.ProxySOCKS5, address: "global.example:1080"}
			path := filepath.Join(t.TempDir(), "session")
			if err := os.WriteFile(path, []byte("Protocol=ssh\n"+test.session), 0o600); err != nil {
				t.Fatal(err)
			}
			result, err := sessionimport.ParsePuTTY(path)
			if err != nil {
				t.Fatal(err)
			}
			plan := state.sessionImportPlan(result)
			if len(plan.hosts) != 1 {
				t.Fatalf("hosts = %+v", plan.hosts)
			}
			// As it is after a restart, too.
			host := plan.hosts[0]
			restored := host
			restored.Proxy = restoredHostProxy(savedHostProxy(host.Proxy))
			for _, host := range []Host{host, restored} {
				got := ""
				if route := state.proxyForHost(host); route.Uses(host.Address) {
					got = route.Address
				}
				if got != test.want {
					t.Errorf("proxy = %q, want %q (host proxy %+v)", got, test.want, host.Proxy)
				}
			}
		})
	}
}
