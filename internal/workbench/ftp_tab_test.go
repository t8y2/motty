package workbench

import (
	"context"
	"errors"
	"testing"

	"motty/internal/ftpclient"
)

// An FTP host has no terminal, so its manager is the session: opening one makes
// a file tab even when the file-transfer setting says a separate window, and it
// needs no native window factory at all.
func TestFTPOpensAsATabWhateverTheWindowSettingSays(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.options.Invalidate = func() {}
	state.openFTP = func(context.Context, Host, string) (*ftpclient.Client, error) {
		return nil, errors.New("no server in this test")
	}
	host := Host{ID: state.nextHostID, Label: "files", Address: "files.example.com", User: "ops", Port: 21, Protocol: protocolFTP}
	host.finish()
	state.hosts = append(state.hosts, host)
	state.sftpOpenMode = sftpOpenWindow

	state.openHostSFTPWindow(host)
	if len(state.sftpTabs) != 1 || state.activeSection != sectionSFTP || state.activeSFTPTab == 0 {
		t.Fatalf("FTP opened as a tab: tabs %d, section %v, active %d", len(state.sftpTabs), state.activeSection, state.activeSFTPTab)
	}
	w := state.sftpTabs[0]
	if w.session.HostID != host.ID {
		t.Fatalf("tab host = %d, want %d", w.session.HostID, host.ID)
	}
}
