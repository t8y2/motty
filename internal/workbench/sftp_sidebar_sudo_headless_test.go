//go:build darwin || linux || windows

package workbench

import (
	"testing"

	"motty/internal/sftpclient"
)

type sidebarSudoTestConn struct {
	*fakeConn
	remote sftpclient.Remote
}

func (conn sidebarSudoTestConn) OpenSudoSFTP(string) (sftpclient.Remote, error) {
	return conn.remote, nil
}

func TestSFTPPanelSudoToolbarOpensExistingPrompt(t *testing.T) {
	state, session, fake, remote := openTestSFTP(t)
	session.conn = sidebarSudoTestConn{fake, remote}
	view := openSFTPColumnPreview(t, state)

	more, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSFTPHeaderMore)
	if !ok {
		t.Fatal("file sidebar toolbar is not visible")
	}
	for _, hit := range view.Snapshot().Hits {
		if hit.Label != state.messages.SFTPModeToggle || hit.Disabled {
			continue
		}
		if hit.Bounds.Y != more.Bounds.Y || hit.Bounds.X+hit.Bounds.Width > more.Bounds.X {
			t.Fatalf("sudo is not in the sidebar toolbar: sudo=%+v more=%+v", hit.Bounds, more.Bounds)
		}
		if err := view.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		if state.modal != modalSudoSFTP || state.sudoSFTP.sessionID != session.ID || session.files.sudo {
			t.Fatal("the sidebar sudo button should open the existing password prompt before elevating the session")
		}
		return
	}
	t.Fatal("the remote file sidebar toolbar has no sudo button")
}

func TestSFTPPanelSudoToolbarHiddenForUnsupportedTransfers(t *testing.T) {
	for _, name := range []string{"SCP", "ADB"} {
		t.Run(name, func(t *testing.T) {
			state, session, _, _ := openTestSFTP(t)
			if name == "ADB" {
				session.host.Protocol = protocolADB
			} else {
				session.host.Transfer = transferSCP
			}
			view := openSFTPColumnPreview(t, state)
			if _, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSFTPHeaderMore); !ok {
				t.Fatal("file sidebar toolbar is not visible")
			}
			if _, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSFTPHeaderSudo); ok {
				t.Fatal("the sidebar must not offer sudo for this transfer")
			}
		})
	}
}
