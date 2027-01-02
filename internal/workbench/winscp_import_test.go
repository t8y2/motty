package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"motty/internal/ftpclient"
	"motty/internal/sessionimport"
	"motty/internal/sshconn"
)

// An FTP site of WinSCP becomes an FTP host with its encryption, and reaches
// the server through the proxy the site names.
func TestSessionImportKeepsWinSCPFTPSite(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	path := filepath.Join(t.TempDir(), "WinSCP.ini")
	data := "[Sessions\\files]\nHostName=ftp.example\nUserName=ops\nPortNumber=2121\nFSProtocol=5\nFtps=3\n" +
		"ProxyMethod=3\nProxyHost=proxy.example\nProxyPort=3128\n"
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := sessionimport.ParseWinSCP(path)
	if err != nil {
		t.Fatal(err)
	}
	plan := state.sessionImportPlan(result)
	if len(plan.hosts) != 1 {
		t.Fatalf("hosts = %+v", plan.hosts)
	}
	// As it is after a restart, too.
	host := plan.hosts[0]
	restored := Host{Label: host.Label, Address: host.Address, User: host.User, Port: host.Port}
	if !restored.applyTransport(host.transport()) {
		t.Fatal("the saved host is not valid")
	}
	for _, host := range []Host{host, restored} {
		if host.Protocol != protocolFTP || host.FTPMode != ftpclient.TLSRequired || host.Port != 2121 || host.User != "ops" {
			t.Errorf("host = %+v", host)
		}
		if route := state.proxyForHost(host); !route.Uses("ftp.example:2121") || route.Kind != sshconn.ProxyHTTPConnect || route.Address != "proxy.example:3128" {
			t.Errorf("proxy = %+v", route)
		}
	}
}
