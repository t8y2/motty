package workbench

import (
	"context"
	"errors"
	"testing"

	"motty/internal/ftpclient"
)

// An FTP host has no terminal, so its manager is the whole session: it opens
// in the shared SFTP workspace as a tab, with no native window needed, and the
// tab dials an FTP connection instead of an SSH one.
func TestFTPOpensInTheSFTPWorkspace(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.options.Invalidate = func() {}
	state.openFTP = func(context.Context, Host, string) (*ftpclient.Client, error) {
		return nil, errors.New("no server in this test")
	}
	host := Host{ID: state.nextHostID, Label: "files", Address: "files.example.com", User: "ops", Port: 21, Protocol: protocolFTP}
	host.finish()
	state.hosts = append(state.hosts, host)

	if state.openHostSession(host) != nil || len(state.sessions) != 0 {
		t.Fatal("unexpected terminal session")
	}
	w := state.sftpWorkspace
	if w == nil {
		t.Fatal("FTP host opened no SFTP workspace")
	}
	var found *sftpPaneTab
	for _, tab := range w.allTabs() {
		if tab.hostID == host.ID && tab.kind == sftpPaneRemote {
			found = tab
		}
	}
	if found == nil {
		t.Fatalf("FTP host opened no remote tab for host %d", host.ID)
	}
	defer found.session.conn.Cancel()
	if found.session.host.Protocol != protocolFTP {
		t.Fatalf("tab host protocol = %d, want FTP", found.session.host.Protocol)
	}
}

func TestFTPModeRoundTrip(t *testing.T) {
	for _, mode := range []ftpclient.TLSMode{ftpclient.TLSRequired, ftpclient.TLSOff, ftpclient.TLSImplicit} {
		h := Host{Protocol: protocolFTP, Address: "files.example.org", User: "alice", FTPMode: mode}
		h.normalizeEndpoint()
		if (mode == ftpclient.TLSImplicit && h.Port != 990) || (mode != ftpclient.TLSImplicit && h.Port != 21) {
			t.Fatalf("mode=%q port=%d", mode, h.Port)
		}
		saved := savedHost{ID: "host_ftp", Label: "files", Address: h.Address, User: h.User, Port: h.Port, savedTransport: h.transport()}
		hosts, _ := decodeHosts([]savedHost{saved}, nil, 1)
		if len(hosts) != 1 || !sameEndpoint(hosts[0], h) {
			t.Fatalf("lost mode %q: %+v", mode, hosts)
		}
		if sheet, ok := hostSheetTransport(hostSheetProtocolOf(h)); !ok || sheet.Protocol != "ftp" || sheet.FTPMode != mode {
			t.Fatal("Excel round trip", mode)
		}
	}
}

func TestFTPEncodingRoundTrip(t *testing.T) {
	for _, encoding := range []string{"GBK", "Shift_JIS"} {
		h := Host{Protocol: protocolFTP, Address: "files.example.org", User: "alice", FTPMode: ftpclient.TLSRequired, Encoding: encoding}
		h.normalizeEndpoint()
		saved := savedHost{ID: "host_ftp", Label: "files", Address: h.Address, User: h.User, Port: h.Port, savedTransport: h.transport()}
		if saved.Encoding != encoding {
			t.Fatalf("saved encoding = %q, want %q", saved.Encoding, encoding)
		}
		hosts, _ := decodeHosts([]savedHost{saved}, nil, 1)
		if len(hosts) != 1 || hosts[0].Encoding != encoding {
			t.Fatalf("restored hosts = %+v, want encoding %q", hosts, encoding)
		}
	}
}

func TestFTPLaunchConfirmation(t *testing.T) {
	for _, link := range []string{"ftp://u:p@files.example.org", "ftps://u:p@files.example.org", "xftp://ftp://u:p@files.example.org"} {
		_, _, confirm, _, _ := launchText([]string{link})
		c, err := parseConnection(link)
		if !confirm || err != nil || !c.files || c.protocol != protocolFTP || c.user != "u" || c.password != "p" || c.port != 21 {
			t.Errorf("failed to parse %q: %v", link, err)
		}
	}
}
