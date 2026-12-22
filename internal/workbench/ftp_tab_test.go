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

	state.openHostSFTPWindow(host)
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
	if found.session.host.Protocol != protocolFTP {
		t.Fatalf("tab host protocol = %d, want FTP", found.session.host.Protocol)
	}
}
